package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/domain"
	"syn/internal/service"
)

// QuoteVoteButtonPrefix is the custom ID prefix for the interactive community vote button.
const QuoteVoteButtonPrefix = "btn_quote_vote:"

// DefaultQuoteChannelName is the default channel name for the Quote Hall of Fame.
const DefaultQuoteChannelName = "🏆-questionable-quotes"

// QuoteChannelTopic is the channel topic set on the Hall of Fame channel.
const QuoteChannelTopic = "🏆 Quote Hall of Fame — Questionable & out-of-context quotes from the server! Vote on your favorites!"

var discordMessageLinkRegex = regexp.MustCompile(`https?://(?:ptb\.|canary\.)?discord(?:app)?\.com/channels/(?:\d+|@me)/(\d+)/(\d+)`)

// QuoteMessageCommandDefinition returns the Message Context Menu application command definition.
// Note: Per Discord API constraints, MessageApplicationCommand MUST have Description: "".
func QuoteMessageCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false
	return &discordgo.ApplicationCommand{
		Name:         "Quote to Hall of Fame",
		Type:         discordgo.MessageApplicationCommand,
		Description:  "",
		DMPermission: &dmPermission,
	}
}

// QuoteCommandDefinition returns the /quote slash command specification.
func QuoteCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "quote",
		Description:  "Submit and vote on questionable quotes for the Quote Hall of Fame",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "voice",
				Description: "Submit a questionable out-of-context quote uttered on a voice call",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "speaker",
						Description: "The member who uttered the questionable quote",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
					{
						Name:        "quote",
						Description: "The quote uttered (out of context)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "context",
						Description: "Optional funny/spicy context notes (e.g. 'during gaming night', 'at 3 AM')",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "message",
				Description: "Submit a questionable text quote via message link or message ID",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "link",
						Description: "Discord message link or message ID to quote",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "context",
						Description: "Optional context notes",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "leaderboard",
				Description: "View the top questionable quotes and vote counts for this week",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "status",
				Description: "View the current bot custom status and active winning quote of the week",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "setup",
				Description: "[Staff Only] Provision or set the Quote Hall of Fame channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Existing text channel to use (omit to auto-create #🏆-questionable-quotes)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
						},
						Required: false,
					},
				},
			},
			{
				Name:        "rollover",
				Description: "[Staff Only] Trigger weekly calculation to crown the winning quote",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "set-winner",
				Description: "[Staff Only] Manually set a quote as active winner",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "quote_id",
						Description: "The ID of the quote to crown as active winner",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
				},
			},
		},
	}
}

// QuoteHandler handles /quote slash commands, context menu submissions, and voting buttons.
type QuoteHandler struct {
	svc    *service.QuoteService
	cfg    *config.Config
	cache  *cache.ResourceCache
	logger *slog.Logger
}

// NewQuoteHandler constructs a new QuoteHandler.
func NewQuoteHandler(svc *service.QuoteService, cfg *config.Config, cache *cache.ResourceCache, logger *slog.Logger) *QuoteHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &QuoteHandler{
		svc:    svc,
		cfg:    cfg,
		cache:  cache,
		logger: logger,
	}
}

// HandleQuoteCommand routes /quote slash command subcommands.
func (h *QuoteHandler) HandleQuoteCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		respondEphemeral(s, i, "Invalid quote command. Use `/quote voice`, `/quote message`, or `/quote leaderboard`.")
		return
	}

	subCmd := cmdData.Options[0]
	switch subCmd.Name {
	case "voice":
		h.handleVoice(s, i, cmdData, subCmd)
	case "message":
		h.handleMessage(s, i, subCmd)
	case "leaderboard":
		h.handleLeaderboard(s, i)
	case "status":
		h.handleStatus(s, i)
	case "setup":
		h.handleSetup(s, i, cmdData, subCmd)
	case "rollover":
		h.handleRollover(s, i)
	case "set-winner":
		h.handleSetWinner(s, i, subCmd)
	default:
		respondEphemeral(s, i, fmt.Sprintf("Unknown subcommand: `%s`", subCmd.Name))
	}
}

// HandleQuoteMessageContextMenu handles right-click message -> Apps -> "Quote to Hall of Fame".
func (h *QuoteHandler) HandleQuoteMessageContextMenu(s *discordgo.Session, i *discordgo.InteractionCreate) {
	cmdData := i.ApplicationCommandData()
	targetMsgID := cmdData.TargetID
	if targetMsgID == "" {
		respondEphemeral(s, i, "❌ Could not determine target message.")
		return
	}

	var targetMsg *discordgo.Message
	if cmdData.Resolved != nil && cmdData.Resolved.Messages != nil {
		targetMsg = cmdData.Resolved.Messages[targetMsgID]
	}
	if targetMsg == nil {
		var err error
		targetMsg, err = s.ChannelMessage(i.ChannelID, targetMsgID)
		if err != nil {
			h.logger.Warn("failed to fetch target message for context menu quote", "message_id", targetMsgID, "error", err)
			respondEphemeral(s, i, "❌ Could not retrieve that message. The bot may lack permissions in that channel.")
			return
		}
	}

	h.submitMessageQuote(s, i, targetMsg, "")
}

// HandleComponentInteraction processes button clicks on quotes (e.g. btn_quote_vote:<id>).
func (h *QuoteHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	compData := i.MessageComponentData()
	if !strings.HasPrefix(compData.CustomID, QuoteVoteButtonPrefix) {
		return false
	}

	quoteID := strings.TrimPrefix(compData.CustomID, QuoteVoteButtonPrefix)
	var voterID string
	if i.Member != nil && i.Member.User != nil {
		voterID = i.Member.User.ID
	} else if i.User != nil {
		voterID = i.User.ID
	}

	if voterID == "" {
		respondEphemeral(s, i, "❌ Unable to determine voter identity.")
		return true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	voted, newCount, _, err := h.svc.Vote(ctx, quoteID, voterID, i.GuildID)
	if err != nil {
		if errors.Is(err, domain.ErrSelfVoteNotAllowed) {
			respondEphemeral(s, i, "🚫 **Self-voting is not allowed!** You cannot vote for your own quote. Let the community decide!")
			return true
		}
		if errors.Is(err, domain.ErrQuoteNotFound) {
			respondEphemeral(s, i, "❌ This quote could not be found in the database.")
			return true
		}
		h.logger.Error("failed to process quote vote", "quote_id", quoteID, "user_id", voterID, "error", err)
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to register vote: %v", err))
		return true
	}

	if voted {
		respondEphemeral(s, i, fmt.Sprintf("🏆 **Vote cast!** You voted for this questionable quote. Current votes: **%d**", newCount))
	} else {
		respondEphemeral(s, i, fmt.Sprintf("↩️ **Vote withdrawn.** Your vote has been removed. Current votes: **%d**", newCount))
	}

	return true
}

func (h *QuoteHandler) handleVoice(s *discordgo.Session, i *discordgo.InteractionCreate, data discordgo.ApplicationCommandInteractionData, opt *discordgo.ApplicationCommandInteractionDataOption) {
	var speaker *discordgo.User
	var quoteText, contextNotes string

	for _, subOpt := range opt.Options {
		switch subOpt.Name {
		case "speaker":
			speaker = resolveTargetUser(s, data, subOpt)
		case "quote":
			quoteText = subOpt.StringValue()
		case "context":
			contextNotes = subOpt.StringValue()
		}
	}

	if speaker == nil {
		respondEphemeral(s, i, "❌ Please specify the speaker of the quote.")
		return
	}
	quoteText = strings.TrimSpace(quoteText)
	if quoteText == "" {
		respondEphemeral(s, i, "❌ Quote content cannot be empty.")
		return
	}

	submitterID, submitterName := extractUser(i)

	// Ensure Hall of Fame channel is configured
	if err := h.ensureServiceChannel(s, i.GuildID); err != nil {
		respondEphemeral(s, i, "⚠️ Quote Hall of Fame channel is not configured. Please have staff run `/quote setup`.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	createdQuote, err := h.svc.SubmitVoiceQuote(
		ctx,
		i.GuildID,
		submitterID,
		submitterName,
		speaker.ID,
		speaker.Username,
		quoteText,
		contextNotes,
	)
	if err != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to submit voice quote: %v", err))
		return
	}

	hofChannelID := h.svc.ChannelID()
	respondEphemeral(s, i, fmt.Sprintf("✅ **Questionable Quote submitted!**\nSpeaker: <@%s>\nPosted to <#%s> for weekly voting!", createdQuote.AuthorID, hofChannelID))
}

func (h *QuoteHandler) handleMessage(s *discordgo.Session, i *discordgo.InteractionCreate, opt *discordgo.ApplicationCommandInteractionDataOption) {
	var link, contextNotes string
	for _, subOpt := range opt.Options {
		switch subOpt.Name {
		case "link":
			link = subOpt.StringValue()
		case "context":
			contextNotes = subOpt.StringValue()
		}
	}

	chanID, msgID, err := parseMessageLink(link, i.ChannelID)
	if err != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}

	targetMsg, err := s.ChannelMessage(chanID, msgID)
	if err != nil {
		h.logger.Warn("failed to fetch message for quote", "channel_id", chanID, "message_id", msgID, "error", err)
		respondEphemeral(s, i, "❌ Could not retrieve that message. Check that the link or ID is correct and that the bot has permission to view that channel.")
		return
	}

	h.submitMessageQuote(s, i, targetMsg, contextNotes)
}

func (h *QuoteHandler) submitMessageQuote(s *discordgo.Session, i *discordgo.InteractionCreate, targetMsg *discordgo.Message, contextNotes string) {
	if targetMsg == nil {
		respondEphemeral(s, i, "❌ Target message was nil.")
		return
	}

	content := strings.TrimSpace(targetMsg.Content)
	if content == "" {
		if len(targetMsg.Attachments) > 0 {
			content = "[Image / Attachment]"
		} else if len(targetMsg.Embeds) > 0 {
			content = "[Embed]"
		} else {
			respondEphemeral(s, i, "❌ That message has no readable text content to quote.")
			return
		}
	}

	var authorID, authorName string
	if targetMsg.Author != nil {
		authorID = targetMsg.Author.ID
		authorName = targetMsg.Author.Username
	}

	submitterID, submitterName := extractUser(i)
	msgURL := fmt.Sprintf("https://discord.com/channels/%s/%s/%s", i.GuildID, targetMsg.ChannelID, targetMsg.ID)

	if err := h.ensureServiceChannel(s, i.GuildID); err != nil {
		respondEphemeral(s, i, "⚠️ Quote Hall of Fame channel is not configured. Please have staff run `/quote setup`.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	createdQuote, err := h.svc.SubmitTextQuote(
		ctx,
		i.GuildID,
		submitterID,
		submitterName,
		authorID,
		authorName,
		content,
		targetMsg.ChannelID,
		targetMsg.ID,
		msgURL,
		contextNotes,
	)
	if err != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to submit quote: %v", err))
		return
	}

	hofChannelID := h.svc.ChannelID()
	respondEphemeral(s, i, fmt.Sprintf("✅ **Questionable Quote submitted to the Hall of Fame!**\nQuoted <@%s>\nPosted to <#%s> for weekly voting! [Jump to Message](%s)", createdQuote.AuthorID, hofChannelID, msgURL))
}

func (h *QuoteHandler) handleLeaderboard(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	weekStart := domain.StartOfWeek(now)

	quotes, err := h.svc.Leaderboard(ctx, i.GuildID, weekStart, 10)
	if err != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to fetch leaderboard: %v", err))
		return
	}

	embed := buildLeaderboardEmbed(quotes, weekStart)
	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{embed},
		},
	})
}

func (h *QuoteHandler) handleStatus(s *discordgo.Session, i *discordgo.InteractionCreate) {
	cfg := h.svc.Config()

	var activeQuote *domain.Quote
	if cfg.ActiveWinnerQuoteID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		activeQuote, _ = h.svc.GetQuote(ctx, cfg.ActiveWinnerQuoteID)
	}

	embed := buildStatusEmbed(cfg, activeQuote)
	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{embed},
		},
	})
}

func (h *QuoteHandler) handleSetup(s *discordgo.Session, i *discordgo.InteractionCreate, data discordgo.ApplicationCommandInteractionData, opt *discordgo.ApplicationCommandInteractionDataOption) {
	if !h.isStaff(i.Member) {
		respondEphemeral(s, i, "⛔ **Access Denied.** Only Server Staff may configure the Quote Hall of Fame channel.")
		return
	}

	var targetChannel *discordgo.Channel
	for _, subOpt := range opt.Options {
		if subOpt.Name == "channel" {
			targetChannel = resolveTargetChannel(s, data, subOpt)
		}
	}

	guildID := i.GuildID
	var channelID string
	var err error

	if targetChannel != nil {
		channelID = targetChannel.ID
	} else {
		channelID, err = h.ensureQuoteChannel(s, guildID)
		if err != nil {
			respondEphemeral(s, i, fmt.Sprintf("❌ Failed to create or resolve Hall of Fame channel: %v", err))
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if sErr := h.svc.SetChannelID(ctx, guildID, channelID); sErr != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to persist channel configuration: %v", sErr))
		return
	}

	// Post an introductory welcome notice in the channel
	welcomeEmbed := buildQuoteSetupWelcomeEmbed()
	_, _ = s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{welcomeEmbed},
	})

	respondEphemeral(s, i, fmt.Sprintf("✅ **Quote Hall of Fame configured!**\nTarget Channel: <#%s>\nCommunity members can now quote messages and voice moments!", channelID))
}

func (h *QuoteHandler) handleRollover(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if !h.isStaff(i.Member) {
		respondEphemeral(s, i, "⛔ **Access Denied.** Only Server Staff can trigger a weekly quote rollover.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	weekStart := domain.StartOfWeek(now)

	winner, statusText, err := h.svc.RolloverWeek(ctx, i.GuildID, weekStart)
	if err != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to execute rollover: %v", err))
		return
	}

	if winner == nil {
		respondEphemeral(s, i, "ℹ️ **Rollover executed, but no quotes with votes were found for this week.** Bot status was not updated.")
		return
	}

	hofChannelID := h.svc.ChannelID()
	respondEphemeral(s, i, fmt.Sprintf("👑 **Weekly Winner Crowned!**\n**Quote:** “%s”\n**Author:** %s\n**Votes:** %d\n**Bot Custom Status Updated:** `%s`\nAnnounced in <#%s>!",
		winner.Content, winner.AuthorName, winner.VoteCount, statusText, hofChannelID))
}

func (h *QuoteHandler) handleSetWinner(s *discordgo.Session, i *discordgo.InteractionCreate, opt *discordgo.ApplicationCommandInteractionDataOption) {
	if !h.isStaff(i.Member) {
		respondEphemeral(s, i, "⛔ **Access Denied.** Only Server Staff can manually crown a quote winner.")
		return
	}

	var quoteID string
	for _, subOpt := range opt.Options {
		if subOpt.Name == "quote_id" {
			quoteID = subOpt.StringValue()
		}
	}

	quoteID = strings.TrimSpace(quoteID)
	if quoteID == "" {
		respondEphemeral(s, i, "❌ Please specify a valid `quote_id`.")
		return
	}

	actorID, _ := extractUser(i)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	winner, statusText, err := h.svc.SetWinnerStatus(ctx, i.GuildID, quoteID, actorID)
	if err != nil {
		respondEphemeral(s, i, fmt.Sprintf("❌ Failed to set winner: %v", err))
		return
	}

	hofChannelID := h.svc.ChannelID()
	respondEphemeral(s, i, fmt.Sprintf("👑 **Quote Manually Crowned as Active Winner!**\n**Quote:** “%s”\n**Author:** %s\n**Bot Custom Status Updated:** `%s`\nAnnounced in <#%s>!",
		winner.Content, winner.AuthorName, statusText, hofChannelID))
}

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

func resolveTargetChannel(s *discordgo.Session, data discordgo.ApplicationCommandInteractionData, opt *discordgo.ApplicationCommandInteractionDataOption) *discordgo.Channel {
	if opt == nil {
		return nil
	}
	if chID, ok := opt.Value.(string); ok && chID != "" {
		if data.Resolved != nil && data.Resolved.Channels != nil {
			if ch, exists := data.Resolved.Channels[chID]; exists && ch != nil {
				return ch
			}
		}
	}
	return opt.ChannelValue(s)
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
