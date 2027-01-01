package filter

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

// FilterHandler coordinates message deletion, ticket creation, staff reload commands,
// and warning actions for banned word violations.
type FilterHandler struct {
	filterSvc         *service.WordFilterService
	ticketSvc         *service.TicketService
	cfg               *config.Config
	cache             *cache.ResourceCache
	logger            *slog.Logger
	onWarningRecorded func(ctx context.Context, s *discordgo.Session, w *domain.UserWarning, totalWarnings int)
}

// SetOnWarningRecorded registers a callback invoked whenever an official warning is recorded
// (via /warn or the filter-ticket warn button), e.g., to publish the entry on the Shame Board.
func (h *FilterHandler) SetOnWarningRecorded(fn func(ctx context.Context, s *discordgo.Session, w *domain.UserWarning, totalWarnings int)) {
	h.onWarningRecorded = fn
}

// NewFilterHandler constructs a new FilterHandler.
func NewFilterHandler(
	filterSvc *service.WordFilterService,
	ticketSvc *service.TicketService,
	cfg *config.Config,
	resCache *cache.ResourceCache,
	logger *slog.Logger,
) *FilterHandler {
	return &FilterHandler{
		filterSvc: filterSvc,
		ticketSvc: ticketSvc,
		cfg:       cfg,
		cache:     resCache,
		logger:    logger,
	}
}

// HandleMessageCreate inspects incoming messages for banned words, deleting violating messages
// and automatically provisioning a ticket for staff review.
func (h *FilterHandler) HandleMessageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m == nil || m.Author == nil || m.Author.Bot {
		return
	}

	// Filter only messages in the configured server
	if h.cfg.GuildID != "" && m.GuildID != "" && m.GuildID != h.cfg.GuildID {
		return
	}

	content := strings.TrimSpace(m.Content)
	if content == "" {
		return
	}

	matched, match := h.filterSvc.CheckMessage(m.ChannelID, content)
	if !matched || match == nil {
		return
	}

	// 1. Immediately delete the violating message
	if err := s.ChannelMessageDelete(m.ChannelID, m.ID); err != nil {
		h.logger.Error("failed to delete filtered message",
			"channel_id", m.ChannelID,
			"message_id", m.ID,
			"author_id", m.Author.ID,
			"error", err,
		)
	} else {
		h.logger.Info("deleted message containing filtered word",
			"channel_id", m.ChannelID,
			"message_id", m.ID,
			"author_id", m.Author.ID,
			"matched_word", match.Word,
			"scope", match.Scope,
		)
	}

	// 2. Asynchronously provision ticket channel and notify staff
	go h.createFilterViolationTicket(s, m.GuildID, m.ChannelID, m.Author, content, match)
}

// HandleComponentInteraction processes button clicks on banned words tickets:
//   - "btn_filter_warn"
//   - "btn_filter_close_no_warn"
func (h *FilterHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	customID := i.MessageComponentData().CustomID

	switch customID {
	case "btn_filter_warn":
		h.handleWarnButton(s, i)
		return true
	case "btn_filter_close_no_warn":
		h.handleCloseNoWarnButton(s, i)
		return true
	default:
		return false
	}
}

func (h *FilterHandler) handleWarnButton(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if !h.canModerate(i.Member) {
		h.respondEphemeral(s, i, "❌ Access Denied: Only server staff and moderators can issue warnings.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminID := i.Member.User.ID
	channelID := i.ChannelID
	guildID := i.GuildID

	// 1. Fetch violation record from database
	violation, err := h.filterSvc.GetViolation(ctx, guildID, channelID)
	if err != nil {
		h.logger.Error("error retrieving violation record for warning", "channel_id", channelID, "error", err)
	}

	targetUserID := ""
	matchedRule := "banned word"
	deletedContent := "(message content unavailable)"
	originChannelID := ""
	ticketID := ""

	if violation != nil {
		targetUserID = violation.UserID
		matchedRule = violation.MatchedWord
		deletedContent = violation.MessageContent
		originChannelID = violation.OriginChannel
		ticketID = violation.TicketID
	}

	// Fallback to ticket record if violation not found
	if targetUserID == "" {
		if ticket, tErr := h.ticketSvc.GetTicketByChannel(ctx, guildID, channelID); tErr == nil && ticket != nil {
			targetUserID = ticket.CreatorID
			ticketID = ticket.ID
		}
	}

	if targetUserID == "" {
		h.respondEphemeral(s, i, "❌ Could not resolve the offending user for this ticket.")
		return
	}

	// 2. Persist formal warning record in PostgreSQL
	warning := &domain.UserWarning{
		GuildID:        guildID,
		UserID:         targetUserID,
		AdminID:        adminID,
		MessageContent: deletedContent,
		RuleMatched:    matchedRule,
		ChannelID:      originChannelID,
		TicketID:       ticketID,
		Reason:         fmt.Sprintf("Filtered word violation: %s", matchedRule),
		CreatedAt:      time.Now().UTC(),
	}

	if err := h.filterSvc.RecordWarning(ctx, warning); err != nil {
		h.logger.Error("failed to persist user warning", "error", err, "user_id", targetUserID)
		h.respondEphemeral(s, i, "❌ Database error while recording warning. Please check logs.")
		return
	}

	h.logger.Info("user warning recorded successfully",
		"user_id", targetUserID,
		"admin_id", adminID,
		"rule_matched", matchedRule,
		"channel_id", channelID,
	)

	totalWarnings := 1
	if allWarnings, wErr := h.filterSvc.GetWarnings(ctx, guildID, targetUserID); wErr == nil && len(allWarnings) > 0 {
		totalWarnings = len(allWarnings)
	}
	if h.onWarningRecorded != nil {
		h.onWarningRecorded(ctx, s, warning, totalWarnings)
	}

	// 3. Close the ticket in database
	resolution := fmt.Sprintf("Warned by <@%s> for filtered word: %s", adminID, matchedRule)
	closedTicket, cErr := h.ticketSvc.CloseTicket(ctx, guildID, channelID, adminID, i.Member.Roles, resolution)
	if cErr != nil && !errors.Is(cErr, domain.ErrTicketAlreadyClosed) {
		h.logger.Warn("error marking filter ticket closed", "error", cErr, "channel_id", channelID)
	}

	// 4. Send confirmation embed into the ticket channel
	warnEmbed := &discordgo.MessageEmbed{
		Title: "⚠️ Official Warning Issued",
		Description: fmt.Sprintf(
			"<@%s> has been issued an official moderation warning by <@%s>.\n\n"+
				"**Violation:** Filtered word `||%s||`\n"+
				"**Recorded Message Snippet:**\n> %s\n\n"+
				"*A permanent record of this warning has been added to the database.\n"+
				"This channel will be archived and deleted in 5 seconds.*",
			targetUserID, adminID, matchedRule, deletedContent,
		),
		Color:     0xE74C3C, // Red
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{warnEmbed},
		},
	})

	// 5. Log resolution to audit channel
	if closedTicket != nil {
		h.logTicketClosure(s, closedTicket, adminID)
	}

	// 6. Delete ticket channel after 5 seconds
	time.AfterFunc(5*time.Second, func() {
		if _, err := s.ChannelDelete(channelID); err != nil {
			h.logger.Warn("failed to delete ticket channel after warning", "channel_id", channelID, "error", err)
		}
	})
}

func (h *FilterHandler) handleCloseNoWarnButton(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if !h.canModerate(i.Member) {
		h.respondEphemeral(s, i, "❌ Access Denied: Only server staff and moderators can close tickets.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminID := i.Member.User.ID
	channelID := i.ChannelID
	guildID := i.GuildID

	// Close the ticket in database without recording a warning
	resolution := fmt.Sprintf("Dismissed / Closed without warning by <@%s>", adminID)
	closedTicket, cErr := h.ticketSvc.CloseTicket(ctx, guildID, channelID, adminID, i.Member.Roles, resolution)
	if cErr != nil && !errors.Is(cErr, domain.ErrTicketAlreadyClosed) {
		h.logger.Warn("error marking filter ticket closed", "error", cErr, "channel_id", channelID)
	}

	closeEmbed := &discordgo.MessageEmbed{
		Title: "✖️ Ticket Closed Without Warning",
		Description: fmt.Sprintf(
			"This incident was reviewed and dismissed by <@%s>. No moderation warning was recorded.\n\n"+
				"*This channel will be archived and deleted in 5 seconds.*",
			adminID,
		),
		Color:     0x95A5A6, // Gray
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{closeEmbed},
		},
	})

	// Log closure to audit channel
	if closedTicket != nil {
		h.logTicketClosure(s, closedTicket, adminID)
	}

	// Delete channel after 5 seconds
	time.AfterFunc(5*time.Second, func() {
		if _, err := s.ChannelDelete(channelID); err != nil {
			h.logger.Warn("failed to delete ticket channel after dismissal", "channel_id", channelID, "error", err)
		}
	})
}

// canModerate returns true if the member holds any configured Server Staff role
// or Discord moderation permissions (Administrator, Moderate Members, Kick, Ban, or Manage Messages).
func (h *FilterHandler) canModerate(member *discordgo.Member) bool {
	if member == nil {
		return false
	}
	if h.filterSvc != nil && h.filterSvc.IsStaff(member.Roles) {
		return true
	}
	const modPerms = discordgo.PermissionAdministrator |
		discordgo.PermissionModerateMembers |
		discordgo.PermissionKickMembers |
		discordgo.PermissionBanMembers |
		discordgo.PermissionManageMessages
	return member.Permissions&modPerms != 0
}

func (h *FilterHandler) respondEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, msg string) {
	common.RespondEphemeral(s, i, msg)
}
