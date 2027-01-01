package shameboard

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
	"syn/internal/domain"
	"syn/internal/service"
)

// ShameDiscord abstracts the Discord session methods required by ShameBoardHandler for testability.
type ShameDiscord interface {
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
	ChannelMessageEditComplex(m *discordgo.MessageEdit, options ...discordgo.RequestOption) (*discordgo.Message, error)
	InteractionRespond(interaction *discordgo.Interaction, resp *discordgo.InteractionResponse, options ...discordgo.RequestOption) error
}

// ShameBoardHandler manages /shameboard commands, automatic warning posts,
// shamed-user-only apology modals, and moderator/admin apology removal.
type ShameBoardHandler struct {
	svc    *service.ShameBoardService
	cfg    *config.Config
	cache  *cache.ResourceCache
	logger *slog.Logger
}

// NewShameBoardHandler constructs a new ShameBoardHandler.
func NewShameBoardHandler(
	svc *service.ShameBoardService,
	cfg *config.Config,
	resCache *cache.ResourceCache,
	logger *slog.Logger,
) *ShameBoardHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &ShameBoardHandler{
		svc:    svc,
		cfg:    cfg,
		cache:  resCache,
		logger: logger,
	}
}

// PostWarningToShameBoard publishes a newly recorded warning to the guild's Shame Board channel.
// It is designed to plug directly into FilterHandler.SetOnWarningRecorded.
func (h *ShameBoardHandler) PostWarningToShameBoard(
	ctx context.Context,
	s *discordgo.Session,
	w *domain.UserWarning,
	totalWarnings int,
) {
	if s == nil {
		return
	}
	h.postWarningWithClient(ctx, s, w, totalWarnings)
}

func (h *ShameBoardHandler) postWarningWithClient(
	ctx context.Context,
	client ShameDiscord,
	w *domain.UserWarning,
	totalWarnings int,
) {
	if client == nil || w == nil || h.svc == nil {
		return
	}

	guildID := w.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	channelID := h.resolveChannelID(guildID)
	if channelID == "" {
		h.logger.Debug("shame board channel not configured; skipping warning post", "guild_id", guildID, "user_id", w.UserID)
		return
	}

	if totalWarnings < 1 {
		totalWarnings = 1
	}

	entry := &domain.ShameBoardEntry{
		GuildID:        guildID,
		WarningID:      w.ID,
		ChannelID:      channelID,
		UserID:         w.UserID,
		AdminID:        w.AdminID,
		Reason:         w.Reason,
		RuleMatched:    w.RuleMatched,
		MessageSnippet: w.MessageContent,
		WarningCount:   totalWarnings,
		CreatedAt:      w.CreatedAt,
	}

	if err := h.svc.CreateEntry(ctx, entry); err != nil {
		h.logger.Error("failed to persist shame board entry", "error", err, "user_id", w.UserID, "channel_id", channelID)
		return
	}

	msg, err := client.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:    fmt.Sprintf("🔔 <@%s> has received an official warning.", entry.UserID),
		Embeds:     []*discordgo.MessageEmbed{BuildShamePostEmbed(entry)},
		Components: BuildShamePostComponents(entry),
	})
	if err != nil {
		h.logger.Error("failed to send shame board post to channel", "error", err, "channel_id", channelID, "entry_id", entry.ID)
		return
	}

	if msg != nil && msg.ID != "" {
		if err := h.svc.UpdateMessageID(ctx, entry.ID, msg.ID); err != nil {
			h.logger.Warn("failed to store shame board message ID", "error", err, "entry_id", entry.ID, "message_id", msg.ID)
		}
	}

	h.logger.Info("posted warning to shame board",
		"entry_id", entry.ID,
		"channel_id", channelID,
		"user_id", entry.UserID,
		"admin_id", entry.AdminID,
	)
}

// HandleShameBoardCommand routes /shameboard setup and /shameboard status (Staff Only).
func (h *ShameBoardHandler) HandleShameBoardCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	h.handleCommandWithClient(s, i)
}

func (h *ShameBoardHandler) handleCommandWithClient(client ShameDiscord, i *discordgo.InteractionCreate) {
	if i == nil || i.Member == nil || h.svc == nil || !h.isMemberModerator(i.Member) {
		h.respondEphemeral(client, i, "❌ Access Denied: `/shameboard` is restricted to server staff and administrators.")
		return
	}

	opts := i.ApplicationCommandData().Options
	if len(opts) == 0 {
		h.respondEphemeral(client, i, "Please specify `/shameboard setup [channel]` or `/shameboard status`.")
		return
	}

	subCmd := opts[0]
	switch subCmd.Name {
	case "setup":
		h.handleSetup(client, i, subCmd)
	case "status":
		h.handleStatus(client, i)
	default:
		h.respondEphemeral(client, i, fmt.Sprintf("Unknown `/shameboard` subcommand: `%s`", subCmd.Name))
	}
}

func (h *ShameBoardHandler) handleSetup(
	client ShameDiscord,
	i *discordgo.InteractionCreate,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	channelID := i.ChannelID
	for _, opt := range subCmd.Options {
		if opt.Name == "channel" {
			if rawID, ok := opt.Value.(string); ok && strings.TrimSpace(rawID) != "" {
				channelID = strings.TrimSpace(rawID)
			}
		}
	}

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	actorID := extractInteractionUserID(i)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := h.svc.SetChannel(ctx, guildID, channelID, actorID); err != nil {
		h.logger.Error("failed to configure shame board channel", "error", err, "guild_id", guildID, "channel_id", channelID)
		h.respondEphemeral(client, i, fmt.Sprintf("❌ Failed to save Shame Board channel: %v", err))
		return
	}

	h.respondEphemeral(client, i, fmt.Sprintf(
		"✅ **Shame Board configured!** All official warnings will now be published in <#%s> with shamed-user apology and moderator removal controls.",
		channelID,
	))
}

func (h *ShameBoardHandler) handleStatus(client ShameDiscord, i *discordgo.InteractionCreate) {
	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	channelID := h.resolveChannelID(guildID)
	stats, err := h.svc.GetStats(ctx, guildID)
	if err != nil {
		h.logger.Warn("failed to fetch shame board stats", "error", err, "guild_id", guildID)
	}

	_ = client.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{BuildShameStatusEmbed(channelID, stats)},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

// HandleComponentInteraction processes button clicks on Shame Board posts.
func (h *ShameBoardHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	return h.handleComponentWithClient(s, i)
}

func (h *ShameBoardHandler) handleComponentWithClient(client ShameDiscord, i *discordgo.InteractionCreate) bool {
	if i == nil || i.Interaction == nil {
		return false
	}

	customID := i.MessageComponentData().CustomID
	switch {
	case strings.HasPrefix(customID, ShameApologyButtonPrefix):
		entryID := strings.TrimPrefix(customID, ShameApologyButtonPrefix)
		h.handleApologyButton(client, i, entryID)
		return true

	case strings.HasPrefix(customID, ShameRemoveApologyButtonPrefix):
		entryID := strings.TrimPrefix(customID, ShameRemoveApologyButtonPrefix)
		h.handleRemoveApologyButton(client, i, entryID)
		return true

	default:
		return false
	}
}

func (h *ShameBoardHandler) handleApologyButton(client ShameDiscord, i *discordgo.InteractionCreate, entryID string) {
	if h.svc == nil {
		h.respondEphemeral(client, i, "❌ Shame Board service is unavailable.")
		return
	}

	actorID := extractInteractionUserID(i)
	if actorID == "" {
		h.respondEphemeral(client, i, "❌ Unable to identify who clicked this button.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	entry, err := h.svc.GetEntry(ctx, entryID)
	if err != nil {
		if errors.Is(err, domain.ErrShameEntryNotFound) {
			h.respondEphemeral(client, i, "❌ This Shame Board entry could not be found.")
			return
		}
		h.logger.Error("failed to load shame board entry for apology button", "entry_id", entryID, "error", err)
		h.respondEphemeral(client, i, "❌ Could not load this Shame Board post. Please try again.")
		return
	}

	// Strictly enforce that ONLY the shamed member may submit or edit an apology
	if actorID != entry.UserID {
		h.respondEphemeral(client, i, fmt.Sprintf(
			"🚫 **Access Denied:** Only <@%s> can post or edit an apology on this Shame Board entry.",
			entry.UserID,
		))
		return
	}

	if err := client.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: BuildApologyModal(entry),
	}); err != nil {
		h.logger.Error("failed to open shame board apology modal", "entry_id", entryID, "user_id", actorID, "error", err)
	}
}

func (h *ShameBoardHandler) handleRemoveApologyButton(client ShameDiscord, i *discordgo.InteractionCreate, entryID string) {
	if h.svc == nil {
		h.respondEphemeral(client, i, "❌ Shame Board service is unavailable.")
		return
	}

	if !h.isMemberModerator(i.Member) {
		h.respondEphemeral(client, i, "🚫 **Access Denied:** Only moderators and admins can remove an apology from the Shame Board.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	entry, err := h.svc.GetEntry(ctx, entryID)
	if err != nil {
		if errors.Is(err, domain.ErrShameEntryNotFound) {
			h.respondEphemeral(client, i, "❌ This Shame Board entry could not be found.")
			return
		}
		h.logger.Error("failed to load shame board entry for remove apology button", "entry_id", entryID, "error", err)
		h.respondEphemeral(client, i, "❌ Could not load this Shame Board post. Please try again.")
		return
	}

	if strings.TrimSpace(entry.ApologyText) == "" {
		h.respondEphemeral(client, i, "ℹ️ There is currently no active apology on this Shame Board post to remove.")
		return
	}

	if err := client.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: BuildRemoveApologyModal(entry),
	}); err != nil {
		h.logger.Error("failed to open remove apology modal", "entry_id", entryID, "error", err)
	}
}

// HandleModalSubmit processes Shame Board apology and apology-removal modal submissions.
func (h *ShameBoardHandler) HandleModalSubmit(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	return h.handleModalWithClient(s, i)
}

func (h *ShameBoardHandler) handleModalWithClient(client ShameDiscord, i *discordgo.InteractionCreate) bool {
	if i == nil || i.Interaction == nil {
		return false
	}

	modalData := i.ModalSubmitData()
	switch {
	case strings.HasPrefix(modalData.CustomID, ShameApologyModalPrefix):
		entryID := strings.TrimPrefix(modalData.CustomID, ShameApologyModalPrefix)
		h.handleApologyModalSubmit(client, i, entryID, modalData)
		return true

	case strings.HasPrefix(modalData.CustomID, ShameRemoveApologyModalPrefix):
		entryID := strings.TrimPrefix(modalData.CustomID, ShameRemoveApologyModalPrefix)
		h.handleRemoveApologyModalSubmit(client, i, entryID, modalData)
		return true

	default:
		return false
	}
}

func (h *ShameBoardHandler) handleApologyModalSubmit(
	client ShameDiscord,
	i *discordgo.InteractionCreate,
	entryID string,
	modalData discordgo.ModalSubmitInteractionData,
) {
	if h.svc == nil {
		h.respondEphemeral(client, i, "❌ Shame Board service is unavailable.")
		return
	}

	actorID := extractInteractionUserID(i)
	apologyText := extractModalTextInput(modalData, ShameApologyInputID)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	updated, err := h.svc.SubmitApology(ctx, i.GuildID, entryID, actorID, apologyText)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrShameNotTargetUser):
			h.respondEphemeral(client, i, "🚫 **Access Denied:** Only the warned member can submit an apology on this post.")
		case errors.Is(err, domain.ErrShameEntryNotFound):
			h.respondEphemeral(client, i, "❌ This Shame Board entry could not be found.")
		case errors.Is(err, domain.ErrShameApologyEmpty):
			h.respondEphemeral(client, i, "❌ Your apology cannot be blank.")
		case errors.Is(err, domain.ErrShameApologyTooLong):
			h.respondEphemeral(client, i, fmt.Sprintf("❌ Your apology must be %d characters or fewer.", domain.MaxShameApologyLength))
		default:
			h.logger.Error("failed to save shame board apology", "entry_id", entryID, "user_id", actorID, "error", err)
			h.respondEphemeral(client, i, "❌ Failed to save your apology. Please try again.")
		}
		return
	}

	h.refreshShamePostMessage(client, updated, i)
	h.respondEphemeral(client, i, "✅ Your apology has been posted to your Shame Board entry.")
}

func (h *ShameBoardHandler) handleRemoveApologyModalSubmit(
	client ShameDiscord,
	i *discordgo.InteractionCreate,
	entryID string,
	modalData discordgo.ModalSubmitInteractionData,
) {
	if h.svc == nil {
		h.respondEphemeral(client, i, "❌ Shame Board service is unavailable.")
		return
	}

	moderatorID := extractInteractionUserID(i)
	var roles []string
	var hasDiscordModPerm bool
	if i.Member != nil {
		roles = i.Member.Roles
		hasDiscordModPerm = hasModeratorPermissions(i.Member.Permissions)
	}

	reason := extractModalTextInput(modalData, ShameRemoveReasonInputID)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	updated, err := h.svc.RemoveApology(ctx, i.GuildID, entryID, moderatorID, roles, hasDiscordModPerm, reason)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrShameNotModerator):
			h.respondEphemeral(client, i, "🚫 **Access Denied:** Only moderators and admins can remove apologies.")
		case errors.Is(err, domain.ErrShameEntryNotFound):
			h.respondEphemeral(client, i, "❌ This Shame Board entry could not be found.")
		case errors.Is(err, domain.ErrShameNoApologyToRemove):
			h.respondEphemeral(client, i, "ℹ️ There is no active apology left on this post to remove.")
		default:
			h.logger.Error("failed to remove shame board apology", "entry_id", entryID, "moderator_id", moderatorID, "error", err)
			h.respondEphemeral(client, i, "❌ Failed to remove the apology. Please try again.")
		}
		return
	}

	h.refreshShamePostMessage(client, updated, i)
	h.respondEphemeral(client, i, fmt.Sprintf(
		"🗑️ Removed <@%s>'s apology from the Shame Board.\n**Reason:** %s",
		updated.UserID,
		updated.ApologyRemovedReason,
	))
}

func (h *ShameBoardHandler) refreshShamePostMessage(
	client ShameDiscord,
	entry *domain.ShameBoardEntry,
	i *discordgo.InteractionCreate,
) {
	if client == nil || entry == nil {
		return
	}

	channelID := entry.ChannelID
	messageID := entry.MessageID
	if channelID == "" && i != nil {
		channelID = i.ChannelID
	}
	if messageID == "" && i != nil && i.Message != nil {
		messageID = i.Message.ID
	}
	if channelID == "" || messageID == "" {
		return
	}

	embeds := []*discordgo.MessageEmbed{BuildShamePostEmbed(entry)}
	components := BuildShamePostComponents(entry)
	edit := &discordgo.MessageEdit{
		Channel:    channelID,
		ID:         messageID,
		Embeds:     &embeds,
		Components: &components,
	}
	if _, err := client.ChannelMessageEditComplex(edit); err != nil {
		h.logger.Warn("failed to update shame board message embed", "entry_id", entry.ID, "channel_id", channelID, "message_id", messageID, "error", err)
	}
}

func (h *ShameBoardHandler) resolveChannelID(guildID string) string {
	if h.svc != nil {
		if chID := h.svc.ChannelID(guildID); chID != "" {
			return chID
		}
	}
	if h.cfg != nil && strings.TrimSpace(h.cfg.ShameBoardChannelID) != "" {
		return strings.TrimSpace(h.cfg.ShameBoardChannelID)
	}
	if h.cache != nil {
		for _, candidate := range []string{"shame-board", "shameboard", "wall-of-shame", "hall-of-shame"} {
			if id, ok := h.cache.GetChannelID(candidate); ok && id != "" {
				return id
			}
		}
	}
	return ""
}

func (h *ShameBoardHandler) isMemberModerator(member *discordgo.Member) bool {
	if member == nil || h.svc == nil {
		return false
	}
	return h.svc.IsModerator(member.Roles, hasModeratorPermissions(member.Permissions))
}

func hasModeratorPermissions(perms int64) bool {
	const modPerms = discordgo.PermissionAdministrator |
		discordgo.PermissionManageMessages |
		discordgo.PermissionModerateMembers
	return perms&modPerms != 0
}

func (h *ShameBoardHandler) respondEphemeral(client ShameDiscord, i *discordgo.InteractionCreate, msg string) {
	if client == nil || i == nil || i.Interaction == nil {
		return
	}
	_ = client.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: msg,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	})
}

func extractInteractionUserID(i *discordgo.InteractionCreate) string {
	if i == nil {
		return ""
	}
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID
	}
	if i.User != nil {
		return i.User.ID
	}
	return ""
}

func extractModalTextInput(data discordgo.ModalSubmitInteractionData, customID string) string {
	for _, comp := range data.Components {
		switch row := comp.(type) {
		case *discordgo.ActionsRow:
			if val, ok := findTextInputInRow(row.Components, customID); ok {
				return val
			}
		case discordgo.ActionsRow:
			if val, ok := findTextInputInRow(row.Components, customID); ok {
				return val
			}
		}
	}
	return ""
}

func findTextInputInRow(comps []discordgo.MessageComponent, customID string) (string, bool) {
	for _, c := range comps {
		switch input := c.(type) {
		case *discordgo.TextInput:
			if input.CustomID == customID {
				return input.Value, true
			}
		case discordgo.TextInput:
			if input.CustomID == customID {
				return input.Value, true
			}
		}
	}
	return "", false
}
