package filter

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
)

// createFilterViolationTicket opens a private ticket channel, adds the user and staff,
// posts the deleted content with action buttons, and persists the violation.
func (h *FilterHandler) createFilterViolationTicket(
	s *discordgo.Session,
	guildID, originChannelID string,
	author *discordgo.User,
	deletedContent string,
	match *domain.FilterMatch,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	categoryID := h.resolveTicketCategory(s, guildID)

	botID := ""
	if s.State != nil && s.State.User != nil {
		botID = s.State.User.ID
	}
	overwrites := h.buildChannelOverwrites(guildID, author.ID, botID)

	cleanName := common.SanitizeChannelName(strings.ToLower(author.Username))
	if len(cleanName) > 12 {
		cleanName = cleanName[:12]
	}
	channelName := fmt.Sprintf("banned-word-%s", cleanName)

	createdChannel, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:                 channelName,
		Type:                 discordgo.ChannelTypeGuildText,
		ParentID:             categoryID,
		PermissionOverwrites: overwrites,
		Topic:                fmt.Sprintf("Filter violation by %s (%s)", author.Username, author.ID),
	})
	if err != nil {
		h.logger.Error("failed to create ticket channel for filter violation",
			"guild_id", guildID,
			"user_id", author.ID,
			"error", err,
		)
		return
	}

	// Record ticket in database
	ticket, err := h.ticketSvc.CreateTicket(ctx, guildID, createdChannel.ID, author.ID, domain.TicketTypeFilteredWords)
	if err != nil {
		h.logger.Error("failed to record filter violation ticket in database", "error", err, "channel_id", createdChannel.ID)
	}

	ticketID := ""
	if ticket != nil {
		ticketID = ticket.ID
	}

	// Persist violation details in database for staff button resolution
	violation := &domain.FilterViolation{
		GuildID:        guildID,
		ChannelID:      createdChannel.ID,
		TicketID:       ticketID,
		UserID:         author.ID,
		MessageContent: deletedContent,
		MatchedWord:    match.Word,
		OriginChannel:  originChannelID,
		CreatedAt:      time.Now().UTC(),
	}
	if err := h.filterSvc.SaveViolation(ctx, violation); err != nil {
		h.logger.Error("failed to save filter violation record", "error", err, "channel_id", createdChannel.ID)
	}

	// Post violation notice embed and action buttons inside ticket
	h.sendViolationEmbed(s, createdChannel.ID, author, originChannelID, deletedContent, match)
}

func (h *FilterHandler) sendViolationEmbed(
	s *discordgo.Session,
	ticketChannelID string,
	author *discordgo.User,
	originChannelID, deletedContent string,
	match *domain.FilterMatch,
) {
	scopeStr := "🌐 Server-Wide Global Filter"
	if match.Scope == domain.FilterScopeChannel {
		scopeStr = fmt.Sprintf("📍 Channel Specific Filter (<#%s>)", originChannelID)
	}

	displayContent := deletedContent
	if len(displayContent) > 900 {
		displayContent = displayContent[:900] + "... (truncated)"
	}

	embed := &discordgo.MessageEmbed{
		Title: "🚫 Banned Word Violation Detected",
		Description: fmt.Sprintf(
			"A message sent by <@%s> triggered the automated word filter and was immediately deleted.\n\n"+
				"Staff members must review the incident below and choose to either issue a **formal warning** "+
				"or **close without warning**.",
			author.ID,
		),
		Color: 0xE74C3C, // Red
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Offending User",
				Value:  fmt.Sprintf("<@%s> (`%s` / ID: `%s`)", author.ID, author.Username, author.ID),
				Inline: true,
			},
			{
				Name:   "Origin Channel",
				Value:  fmt.Sprintf("<#%s>", originChannelID),
				Inline: true,
			},
			{
				Name:   "Filter Scope",
				Value:  scopeStr,
				Inline: true,
			},
			{
				Name:   "Filtered Word Triggered",
				Value:  fmt.Sprintf("||`%s`||", match.Word),
				Inline: false,
			},
			{
				Name:   "Deleted Message Content",
				Value:  fmt.Sprintf("```\n%s\n```", displayContent),
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Security Suite • Automated Filter Violation",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	actionButtons := discordgo.ActionsRow{
		Components: []discordgo.MessageComponent{
			discordgo.Button{
				CustomID: "btn_filter_warn",
				Label:    "Warn User",
				Style:    discordgo.DangerButton,
				Emoji: &discordgo.ComponentEmoji{
					Name: "⚠️",
				},
			},
			discordgo.Button{
				CustomID: "btn_filter_close_no_warn",
				Label:    "Close without Warning",
				Style:    discordgo.SecondaryButton,
				Emoji: &discordgo.ComponentEmoji{
					Name: "✖️",
				},
			},
		},
	}

	var staffPings strings.Builder
	for _, roleID := range h.cfg.TicketStaffRoleIDs() {
		staffPings.WriteString(fmt.Sprintf("<@&%s> ", roleID))
	}

	content := fmt.Sprintf("<@%s> %s", author.ID, strings.TrimSpace(staffPings.String()))

	_, err := s.ChannelMessageSendComplex(ticketChannelID, &discordgo.MessageSend{
		Content:    content,
		Embeds:     []*discordgo.MessageEmbed{embed},
		Components: []discordgo.MessageComponent{actionButtons},
	})
	if err != nil {
		h.logger.Error("failed to post violation embed to ticket channel",
			"channel_id", ticketChannelID,
			"error", err,
		)
	}
}

func (h *FilterHandler) buildChannelOverwrites(guildID, creatorID, botID string) []*discordgo.PermissionOverwrite {
	var overwrites []*discordgo.PermissionOverwrite

	// 1. Deny @everyone ViewChannel
	overwrites = append(overwrites, &discordgo.PermissionOverwrite{
		ID:    guildID,
		Type:  discordgo.PermissionOverwriteTypeRole,
		Deny:  discordgo.PermissionViewChannel,
		Allow: 0,
	})

	// 2. Allow Bot full channel access
	if botID != "" {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:   botID,
			Type: discordgo.PermissionOverwriteTypeMember,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionManageChannels |
				discordgo.PermissionEmbedLinks |
				discordgo.PermissionAttachFiles |
				discordgo.PermissionReadMessageHistory,
			Deny: 0,
		})
	}

	// 3. Allow Ticket Creator (violator) ViewChannel + ReadMessageHistory
	if creatorID != "" {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:   creatorID,
			Type: discordgo.PermissionOverwriteTypeMember,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionReadMessageHistory |
				discordgo.PermissionAttachFiles,
			Deny: 0,
		})
	}

	// 4. Explicitly deny ViewChannel to Server Helpers and ID Checkers on moderation tickets
	staffSet := make(map[string]struct{})
	for _, roleID := range h.cfg.TicketStaffRoleIDs() {
		staffSet[roleID] = struct{}{}
	}
	for _, nonTicketRoleID := range h.cfg.NonTicketHelperAndCheckerRoleIDs() {
		if _, isStaff := staffSet[nonTicketRoleID]; isStaff || nonTicketRoleID == guildID {
			continue
		}
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:    nonTicketRoleID,
			Type:  discordgo.PermissionOverwriteTypeRole,
			Deny:  discordgo.PermissionViewChannel,
			Allow: 0,
		})
	}

	// 5. Allow ONLY Server Staff roles full access
	for _, roleID := range h.cfg.TicketStaffRoleIDs() {
		if roleID == "" {
			continue
		}
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:   roleID,
			Type: discordgo.PermissionOverwriteTypeRole,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionReadMessageHistory |
				discordgo.PermissionEmbedLinks |
				discordgo.PermissionAttachFiles |
				discordgo.PermissionManageMessages,
			Deny: 0,
		})
	}

	return overwrites
}

func (h *FilterHandler) resolveTicketCategory(s *discordgo.Session, guildID string) string {
	if h.cfg.TicketCategoryID != "" {
		return h.cfg.TicketCategoryID
	}
	if h.cache != nil {
		if id, exists := h.cache.GetChannelID("ticket"); exists {
			return id
		}
		if id, exists := h.cache.GetChannelID("tickets"); exists {
			return id
		}
	}
	channels, err := s.GuildChannels(guildID)
	if err == nil {
		for _, ch := range channels {
			if ch.Type == discordgo.ChannelTypeGuildCategory {
				lowerName := strings.ToLower(ch.Name)
				if lowerName == "ticket" || lowerName == "tickets" || strings.Contains(lowerName, "ticket") {
					return ch.ID
				}
			}
		}
	}
	return ""
}

func (h *FilterHandler) logTicketClosure(s *discordgo.Session, t *domain.Ticket, closedByID string) {
	logChannelID := h.cfg.TicketLogChannelID
	if logChannelID == "" {
		return
	}

	duration := "N/A"
	if t.ClosedAt != nil {
		duration = t.ClosedAt.Sub(t.CreatedAt).Round(time.Second).String()
	}

	logEmbed := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("📋 Filter Violation Ticket Closed: %s", t.Type.DisplayName()),
		Description: fmt.Sprintf("Ticket channel `<#%s>` (`%s`) was resolved.", t.ChannelID, t.ChannelID),
		Color:       0xE67E22,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Ticket Type",
				Value:  fmt.Sprintf("%s %s", t.Type.Emoji(), t.Type.DisplayName()),
				Inline: true,
			},
			{
				Name:   "Offending User",
				Value:  fmt.Sprintf("<@%s>", t.CreatorID),
				Inline: true,
			},
			{
				Name:   "Closed By",
				Value:  fmt.Sprintf("<@%s>", closedByID),
				Inline: true,
			},
			{
				Name:   "Resolution",
				Value:  t.Resolution,
				Inline: false,
			},
			{
				Name:   "Open Duration",
				Value:  duration,
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Ticket ID: %s", t.ID),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_, _ = s.ChannelMessageSendEmbed(logChannelID, logEmbed)
}

