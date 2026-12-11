package quote

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
	"syn/internal/service"
)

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
		common.RespondEphemeral(s, i, "Invalid quote command. Use `/quote voice`, `/quote message`, or `/quote leaderboard`.")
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
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown subcommand: `%s`", subCmd.Name))
	}
}

// HandleQuoteMessageContextMenu handles right-click message -> Apps -> "Quote to Hall of Fame".
func (h *QuoteHandler) HandleQuoteMessageContextMenu(s *discordgo.Session, i *discordgo.InteractionCreate) {
	cmdData := i.ApplicationCommandData()
	targetMsgID := cmdData.TargetID
	if targetMsgID == "" {
		common.RespondEphemeral(s, i, "❌ Could not determine target message.")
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
			common.RespondEphemeral(s, i, "❌ Could not retrieve that message. The bot may lack permissions in that channel.")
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
		common.RespondEphemeral(s, i, "❌ Unable to determine voter identity.")
		return true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	voted, newCount, _, err := h.svc.Vote(ctx, quoteID, voterID, i.GuildID)
	if err != nil {
		if errors.Is(err, domain.ErrSelfVoteNotAllowed) {
			common.RespondEphemeral(s, i, "🚫 **Self-voting is not allowed!** You cannot vote for your own quote. Let the community decide!")
			return true
		}
		if errors.Is(err, domain.ErrQuoteNotFound) {
			common.RespondEphemeral(s, i, "❌ This quote could not be found in the database.")
			return true
		}
		h.logger.Error("failed to process quote vote", "quote_id", quoteID, "user_id", voterID, "error", err)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to register vote: %v", err))
		return true
	}

	if voted {
		common.RespondEphemeral(s, i, fmt.Sprintf("🏆 **Vote cast!** You voted for this questionable quote. Current votes: **%d**", newCount))
	} else {
		common.RespondEphemeral(s, i, fmt.Sprintf("↩️ **Vote withdrawn.** Your vote has been removed. Current votes: **%d**", newCount))
	}

	return true
}

func (h *QuoteHandler) handleVoice(s *discordgo.Session, i *discordgo.InteractionCreate, data discordgo.ApplicationCommandInteractionData, opt *discordgo.ApplicationCommandInteractionDataOption) {
	var speaker *discordgo.User
	var quoteText, contextNotes string

	for _, subOpt := range opt.Options {
		switch subOpt.Name {
		case "speaker":
			speaker = common.ResolveTargetUser(s, data, subOpt)
		case "quote":
			quoteText = subOpt.StringValue()
		case "context":
			contextNotes = subOpt.StringValue()
		}
	}

	if speaker == nil {
		common.RespondEphemeral(s, i, "❌ Please specify the speaker of the quote.")
		return
	}
	quoteText = strings.TrimSpace(quoteText)
	if quoteText == "" {
		common.RespondEphemeral(s, i, "❌ Quote content cannot be empty.")
		return
	}

	submitterID, submitterName := extractUser(i)

	// Ensure Hall of Fame channel is configured
	if err := h.ensureServiceChannel(s, i.GuildID); err != nil {
		common.RespondEphemeral(s, i, "⚠️ Quote Hall of Fame channel is not configured. Please have staff run `/quote setup`.")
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
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to submit voice quote: %v", err))
		return
	}

	hofChannelID := h.svc.ChannelID()
	common.RespondEphemeral(s, i, fmt.Sprintf("✅ **Questionable Quote submitted!**\nSpeaker: <@%s>\nPosted to <#%s> for weekly voting!", createdQuote.AuthorID, hofChannelID))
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
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}

	targetMsg, err := s.ChannelMessage(chanID, msgID)
	if err != nil {
		h.logger.Warn("failed to fetch message for quote", "channel_id", chanID, "message_id", msgID, "error", err)
		common.RespondEphemeral(s, i, "❌ Could not retrieve that message. Check that the link or ID is correct and that the bot has permission to view that channel.")
		return
	}

	h.submitMessageQuote(s, i, targetMsg, contextNotes)
}

func (h *QuoteHandler) submitMessageQuote(s *discordgo.Session, i *discordgo.InteractionCreate, targetMsg *discordgo.Message, contextNotes string) {
	if targetMsg == nil {
		common.RespondEphemeral(s, i, "❌ Target message was nil.")
		return
	}

	content := strings.TrimSpace(targetMsg.Content)
	if content == "" {
		if len(targetMsg.Attachments) > 0 {
			content = "[Image / Attachment]"
		} else if len(targetMsg.Embeds) > 0 {
			content = "[Embed]"
		} else {
			common.RespondEphemeral(s, i, "❌ That message has no readable text content to quote.")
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
		common.RespondEphemeral(s, i, "⚠️ Quote Hall of Fame channel is not configured. Please have staff run `/quote setup`.")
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
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to submit quote: %v", err))
		return
	}

	hofChannelID := h.svc.ChannelID()
	common.RespondEphemeral(s, i, fmt.Sprintf("✅ **Questionable Quote submitted to the Hall of Fame!**\nQuoted <@%s>\nPosted to <#%s> for weekly voting! [Jump to Message](%s)", createdQuote.AuthorID, hofChannelID, msgURL))
}

func (h *QuoteHandler) handleLeaderboard(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	weekStart := domain.StartOfWeek(now)

	quotes, err := h.svc.Leaderboard(ctx, i.GuildID, weekStart, 10)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to fetch leaderboard: %v", err))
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
		common.RespondEphemeral(s, i, "⛔ **Access Denied.** Only Server Staff may configure the Quote Hall of Fame channel.")
		return
	}

	var targetChannel *discordgo.Channel
	for _, subOpt := range opt.Options {
		if subOpt.Name == "channel" {
			targetChannel = common.ResolveTargetChannel(s, data, subOpt)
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
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to create or resolve Hall of Fame channel: %v", err))
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if sErr := h.svc.SetChannelID(ctx, guildID, channelID); sErr != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to persist channel configuration: %v", sErr))
		return
	}

	// Post an introductory welcome notice in the channel
	welcomeEmbed := buildQuoteSetupWelcomeEmbed()
	_, _ = s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{welcomeEmbed},
	})

	common.RespondEphemeral(s, i, fmt.Sprintf("✅ **Quote Hall of Fame configured!**\nTarget Channel: <#%s>\nCommunity members can now quote messages and voice moments!", channelID))
}

func (h *QuoteHandler) handleRollover(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if !h.isStaff(i.Member) {
		common.RespondEphemeral(s, i, "⛔ **Access Denied.** Only Server Staff can trigger a weekly quote rollover.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	weekStart := domain.StartOfWeek(now)

	winner, statusText, err := h.svc.RolloverWeek(ctx, i.GuildID, weekStart)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to execute rollover: %v", err))
		return
	}

	if winner == nil {
		common.RespondEphemeral(s, i, "ℹ️ **Rollover executed, but no quotes with votes were found for this week.** Bot status was not updated.")
		return
	}

	hofChannelID := h.svc.ChannelID()
	common.RespondEphemeral(s, i, fmt.Sprintf("👑 **Weekly Winner Crowned!**\n**Quote:** “%s”\n**Author:** %s\n**Votes:** %d\n**Bot Custom Status Updated:** `%s`\nAnnounced in <#%s>!",
		winner.Content, winner.AuthorName, winner.VoteCount, statusText, hofChannelID))
}

func (h *QuoteHandler) handleSetWinner(s *discordgo.Session, i *discordgo.InteractionCreate, opt *discordgo.ApplicationCommandInteractionDataOption) {
	if !h.isStaff(i.Member) {
		common.RespondEphemeral(s, i, "⛔ **Access Denied.** Only Server Staff can manually crown a quote winner.")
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
		common.RespondEphemeral(s, i, "❌ Please specify a valid `quote_id`.")
		return
	}

	actorID, _ := extractUser(i)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	winner, statusText, err := h.svc.SetWinnerStatus(ctx, i.GuildID, quoteID, actorID)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to set winner: %v", err))
		return
	}

	hofChannelID := h.svc.ChannelID()
	common.RespondEphemeral(s, i, fmt.Sprintf("👑 **Quote Manually Crowned as Active Winner!**\n**Quote:** “%s”\n**Author:** %s\n**Bot Custom Status Updated:** `%s`\nAnnounced in <#%s>!",
		winner.Content, winner.AuthorName, statusText, hofChannelID))
}
