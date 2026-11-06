package quote

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// DefaultQuoteChannelName is the default channel name for the Quote Hall of Fame.
const DefaultQuoteChannelName = "🏆-questionable-quotes"

// QuoteChannelTopic is the channel topic set on the Hall of Fame channel.
const QuoteChannelTopic = "🏆 Quote Hall of Fame — Questionable & out-of-context quotes from the server! Vote on your favorites!"

var discordMessageLinkRegex = regexp.MustCompile(`https?://(?:ptb\.|canary\.)?discord(?:app)?\.com/channels/(?:\d+|@me)/(\d+)/(\d+)`)

func (h *QuoteHandler) ensureServiceChannel(s *discordgo.Session, guildID string) error {
	if h.svc.ChannelID() != "" {
		return nil
	}
	chID, err := h.ensureQuoteChannel(s, guildID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.svc.SetChannelID(ctx, guildID, chID)
}

func (h *QuoteHandler) ensureQuoteChannel(s *discordgo.Session, guildID string) (string, error) {
	channels, err := s.GuildChannels(guildID)
	if err == nil {
		for _, ch := range channels {
			if ch == nil || ch.Type != discordgo.ChannelTypeGuildText {
				continue
			}
			lower := strings.ToLower(ch.Name)
			if lower == DefaultQuoteChannelName ||
				lower == "questionable-quotes" ||
				lower == "quote-hall-of-fame" ||
				strings.Contains(lower, "hall-of-fame") {
				return ch.ID, nil
			}
		}
	}

	created, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:  DefaultQuoteChannelName,
		Type:  discordgo.ChannelTypeGuildText,
		Topic: QuoteChannelTopic,
	})
	if err != nil {
		return "", fmt.Errorf("creating quote hall of fame channel: %w", err)
	}

	if h.cache != nil {
		h.cache.SetChannel(created.Name, created.ID)
	}
	h.logger.Info("created quote hall of fame channel", "guild_id", guildID, "channel_id", created.ID)
	return created.ID, nil
}

func (h *QuoteHandler) isStaff(member *discordgo.Member) bool {
	if member == nil {
		return false
	}
	if member.Permissions&discordgo.PermissionAdministrator != 0 {
		return true
	}
	if h.cfg == nil {
		return false
	}
	staffRoles := h.cfg.TicketStaffRoleIDs()
	staffSet := make(map[string]struct{}, len(staffRoles))
	for _, r := range staffRoles {
		staffSet[r] = struct{}{}
	}
	for _, r := range member.Roles {
		if _, ok := staffSet[r]; ok {
			return true
		}
	}
	return false
}

func parseMessageLink(input, defaultChannelID string) (string, string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", "", errors.New("message link or ID cannot be empty")
	}

	matches := discordMessageLinkRegex.FindStringSubmatch(input)
	if len(matches) == 3 {
		return matches[1], matches[2], nil
	}

	allDigits := true
	for _, r := range input {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits && len(input) >= 15 {
		if defaultChannelID == "" {
			return "", "", errors.New("cannot resolve message ID without channel context; please provide the full message link")
		}
		return defaultChannelID, input, nil
	}

	return "", "", errors.New("invalid message link or ID format; please provide a Discord message link (e.g. `https://discord.com/channels/.../.../...`) or numeric message ID")
}

func extractUser(i *discordgo.InteractionCreate) (string, string) {
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID, i.Member.User.Username
	}
	if i.User != nil {
		return i.User.ID, i.User.Username
	}
	return "", ""
}

func buildLeaderboardEmbed(quotes []*domain.Quote, weekStart time.Time) *discordgo.MessageEmbed {
	embed := &discordgo.MessageEmbed{
		Title:       "🏆 Quote Hall of Fame — Weekly Leaderboard",
		Description: fmt.Sprintf("Top questionable quotes submitted for the week of **%s**.", weekStart.Format("Jan 02, 2006")),
		Color:       0xF1C40F, // Gold
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Vote on quotes in #🏆-questionable-quotes using the 🏆 button!",
		},
	}

	if len(quotes) == 0 {
		embed.Fields = []*discordgo.MessageEmbedField{
			{
				Name:  "No Quotes Voted On Yet",
				Value: "No questionable quotes have received votes this week yet!\nRight-click any text message -> **Apps** -> **Quote to Hall of Fame**, or run `/quote voice`.",
			},
		}
		return embed
	}

	medals := []string{"🥇", "🥈", "🥉"}
	var sb strings.Builder
	for idx, q := range quotes {
		rank := fmt.Sprintf("#%d", idx+1)
		if idx < len(medals) {
			rank = medals[idx]
		}

		authorLabel := q.AuthorName
		if q.AuthorID != "" {
			authorLabel = fmt.Sprintf("<@%s>", q.AuthorID)
		}

		quoteSnippet := q.Content
		if len([]rune(quoteSnippet)) > 100 {
			quoteSnippet = string([]rune(quoteSnippet)[:97]) + "..."
		}

		linkPart := ""
		if q.SourceMessageURL != "" {
			linkPart = fmt.Sprintf(" • [Jump](%s)", q.SourceMessageURL)
		}

		sb.WriteString(fmt.Sprintf("%s **%d votes** — %s: *“%s”*%s `(ID: %s)`\n\n",
			rank, q.VoteCount, authorLabel, quoteSnippet, linkPart, q.ID))
	}

	embed.Fields = []*discordgo.MessageEmbedField{
		{
			Name:  "Current Standings",
			Value: sb.String(),
		},
	}

	return embed
}

func buildStatusEmbed(cfg domain.QuoteConfig, activeQuote *domain.Quote) *discordgo.MessageEmbed {
	embed := &discordgo.MessageEmbed{
		Title:     "👑 Quote Hall of Fame — Active Bot Status",
		Color:     0x9B59B6, // Purple
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{
			Text: "The winning quote of the week is crowned automatically every 7 days.",
		},
	}

	if cfg.ActiveStatusText == "" {
		embed.Description = "No winning quote is currently active on the bot's status presence."
		return embed
	}

	embed.Description = fmt.Sprintf("The bot is currently wearing this winning questionable quote as its custom status presence:\n\n**`%s`**", cfg.ActiveStatusText)

	if activeQuote != nil {
		authorLabel := activeQuote.AuthorName
		if activeQuote.AuthorID != "" {
			authorLabel = fmt.Sprintf("<@%s>", activeQuote.AuthorID)
		}
		embed.Fields = []*discordgo.MessageEmbedField{
			{
				Name:   "Speaker",
				Value:  authorLabel,
				Inline: true,
			},
			{
				Name:   "Votes Won With",
				Value:  fmt.Sprintf("🏆 %d votes", activeQuote.VoteCount),
				Inline: true,
			},
			{
				Name:   "Quote ID",
				Value:  fmt.Sprintf("`%s`", activeQuote.ID),
				Inline: true,
			},
		}
		if activeQuote.ContextNotes != "" {
			embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
				Name:   "Context Notes",
				Value:  activeQuote.ContextNotes,
				Inline: false,
			})
		}
	}

	return embed
}

func buildQuoteSetupWelcomeEmbed() *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title: "🏆 Welcome to the Quote Hall of Fame!",
		Description: "This channel captures the most wild, hilarious, and questionable out-of-context quotes from our server.\n\n" +
			"Every week, the quote that receives the most votes is crowned the **Quote of the Week** and becomes the **Bot's custom Discord status** for the following week!\n\n" +
			"### 📝 How to Submit Quotes\n" +
			"1. **Text Messages:** Right-click (or long press on mobile) any message → **Apps** → **Quote to Hall of Fame**.\n" +
			"   Or use `/quote message link:<message_link>`.\n" +
			"2. **Voice Calls:** Heard something wild on mic? Use `/quote voice speaker:@user quote:<text>`.\n\n" +
			"### 🗳️ How Voting Works\n" +
			"Click the **🏆 Vote** button underneath any quote to cast your vote! (Self-voting is disabled — let the server decide!).",
		Color: 0xF1C40F, // Gold
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Keep it fun, lighthearted, and respectful! Community Guidelines apply.",
		},
	}
}
