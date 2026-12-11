package id_verify

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

func (h *IDVerifyHandler) resolveVerificationCategory(s *discordgo.Session, guildID string) string {
	if h.cfg.TicketCategoryID != "" {
		return h.cfg.TicketCategoryID
	}

	if h.cache != nil {
		for _, candidate := range []string{"verification", "id-verification", "ticket", "tickets"} {
			if id, exists := h.cache.GetChannelID(candidate); exists {
				return id
			}
		}
	}

	channels, err := s.GuildChannels(guildID)
	if err == nil {
		for _, ch := range channels {
			if ch.Type == discordgo.ChannelTypeGuildCategory {
				lowerName := strings.ToLower(ch.Name)
				if strings.Contains(lowerName, "verif") || strings.Contains(lowerName, "ticket") {
					return ch.ID
				}
			}
		}
	}

	return ""
}

func (h *IDVerifyHandler) buildChannelOverwrites(guildID, userID, botID string) []*discordgo.PermissionOverwrite {
	var reviewerRoleIDs []string
	if h.cfg != nil {
		reviewerRoleIDs = h.cfg.IDVerifyReviewerRoleIDs()
	}
	return h.buildChannelOverwritesWithRoles(guildID, userID, botID, reviewerRoleIDs)
}

func (h *IDVerifyHandler) buildChannelOverwritesWithRoles(guildID, userID, botID string, reviewerRoleIDs []string) []*discordgo.PermissionOverwrite {
	overwrites := []*discordgo.PermissionOverwrite{
		{
			ID:    guildID,
			Type:  discordgo.PermissionOverwriteTypeRole,
			Deny:  discordgo.PermissionViewChannel,
			Allow: 0,
		},
		{
			ID:   userID,
			Type: discordgo.PermissionOverwriteTypeMember,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionReadMessageHistory |
				discordgo.PermissionAttachFiles |
				discordgo.PermissionEmbedLinks,
			Deny: 0,
		},
	}

	// Grant ViewChannel & review permissions to Server Staff, Server Helpers, AND ID Reviewers/Checkers
	seen := map[string]bool{guildID: true}
	for _, reviewerRoleID := range reviewerRoleIDs {
		trimmed := strings.TrimSpace(reviewerRoleID)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:   trimmed,
			Type: discordgo.PermissionOverwriteTypeRole,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionReadMessageHistory |
				discordgo.PermissionAttachFiles |
				discordgo.PermissionEmbedLinks |
				discordgo.PermissionManageMessages,
			Deny: 0,
		})
	}

	if botID != "" {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:   botID,
			Type: discordgo.PermissionOverwriteTypeMember,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionReadMessageHistory |
				discordgo.PermissionAttachFiles |
				discordgo.PermissionEmbedLinks |
				discordgo.PermissionManageChannels |
				discordgo.PermissionManageMessages,
			Deny: 0,
		})
	}

	return overwrites
}

// resolveReviewerRoleIDs returns the deduplicated list of all role IDs authorized to view and
// review 18+ ID verification tickets: configured Server Staff, Server Helpers, and ID Reviewers/Checkers,
// plus any matching role discovered in the guild or resource cache.
func (h *IDVerifyHandler) resolveReviewerRoleIDs(s *discordgo.Session, guildID string) []string {
	var result []string
	seen := make(map[string]struct{})
	addRole := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return
		}
		if _, exists := seen[trimmed]; !exists {
			seen[trimmed] = struct{}{}
			result = append(result, trimmed)
		}
	}

	if h.cfg != nil {
		for _, id := range h.cfg.IDVerifyReviewerRoleIDs() {
			addRole(id)
		}
	}

	if h.cache != nil {
		for _, roleName := range []string{
			"id reviewer", "id reviewers", "id-reviewer", "id-reviewers",
			"id checker", "id checkers", "id-checker", "id-checkers",
			"server helper", "server helpers", "helper", "helpers",
			"staff", "server staff",
		} {
			if id, ok := h.cache.GetRoleID(roleName); ok {
				addRole(id)
			}
		}
	}

	if s != nil && guildID != "" {
		if guildRoles, err := s.GuildRoles(guildID); err == nil {
			for _, gr := range guildRoles {
				if gr != nil && isIDVerifyReviewerRoleName(gr.Name) {
					addRole(gr.ID)
				}
			}
		}
	}

	if h.svc != nil && len(result) > 0 {
		h.svc.AddAllowedRoles(result...)
	}

	return result
}

func (h *IDVerifyHandler) isAuthorizedReviewer(s *discordgo.Session, guildID string, memberRoles []string) bool {
	if h.cfg != nil && h.svc != nil {
		h.svc.AddAllowedRoles(h.cfg.IDVerifyReviewerRoleIDs()...)
	}
	if h.svc != nil && h.svc.IsStaff(memberRoles) {
		return true
	}
	allowed := h.resolveReviewerRoleIDs(s, guildID)
	for _, mr := range memberRoles {
		for _, ar := range allowed {
			if mr == ar {
				return true
			}
		}
	}
	return false
}

// isIDVerificationTicketChannel checks whether channelID is an 18+ ID verification ticket channel
// (either recorded in the id_verification_requests table or a Discord channel named "id-verify-*").
func (h *IDVerifyHandler) isIDVerificationTicketChannel(
	ctx context.Context,
	s *discordgo.Session,
	guildID, channelID string,
) (bool, *domain.IDVerificationRequest) {
	if strings.TrimSpace(channelID) == "" {
		return false, nil
	}

	if h.svc != nil {
		if req, err := h.svc.GetRequestByChannel(ctx, guildID, channelID); err == nil && req != nil {
			return true, req
		}
	}

	if s != nil {
		if ch, err := s.Channel(channelID); err == nil && ch != nil {
			lowerName := strings.ToLower(strings.TrimSpace(ch.Name))
			if strings.HasPrefix(lowerName, "id-verify-") {
				return true, nil
			}
		}
	}

	return false, nil
}

func isIDVerifyReviewerRoleName(name string) bool {
	norm := strings.ToLower(strings.TrimSpace(name))
	norm = strings.ReplaceAll(norm, "_", " ")
	norm = strings.ReplaceAll(norm, "-", " ")
	norm = strings.Join(strings.Fields(norm), " ")
	switch norm {
	case "id reviewer", "id reviewers", "id checker", "id checkers",
		"id verifier", "id verifiers", "server helper", "server helpers",
		"server staff", "staff":
		return true
	}
	return false
}

func (h *IDVerifyHandler) logIDVerifyEvent(
	s *discordgo.Session,
	guildID, title string,
	color int,
	targetUserID, staffUserID, notes string,
) {
	logChannelID := h.cfg.TicketLogChannelID
	if logChannelID == "" && h.cache != nil {
		if id, exists := h.cache.GetChannelID("ticket-logs"); exists {
			logChannelID = id
		} else if id, exists := h.cache.GetChannelID("ticket-log"); exists {
			logChannelID = id
		}
	}
	if logChannelID == "" {
		return
	}

	if strings.TrimSpace(notes) == "" {
		notes = "None"
	}

	embed := &discordgo.MessageEmbed{
		Title: title,
		Color: color,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Member",
				Value:  fmt.Sprintf("<@%s> (`%s`)", targetUserID, targetUserID),
				Inline: true,
			},
			{
				Name:   "Staff Reviewer",
				Value:  fmt.Sprintf("<@%s> (`%s`)", staffUserID, staffUserID),
				Inline: true,
			},
			{
				Name:   "Notes / Reason",
				Value:  notes,
				Inline: false,
			},
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_, _ = s.ChannelMessageSendEmbed(logChannelID, embed)
}

