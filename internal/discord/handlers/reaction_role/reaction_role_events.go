package reaction_role

import (
	"context"
	"errors"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
)

// HandleReactionAdd grants the mapped role when a user clicks a reaction on the panel.
func (h *ReactionRoleHandler) HandleReactionAdd(s *discordgo.Session, r *discordgo.MessageReactionAdd) {
	if r.GuildID == "" || (s.State.User != nil && r.UserID == s.State.User.ID) {
		return
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(r.UserID)
		defer unlock()
	}

	emojiKey := r.Emoji.APIName()
	h.logger.Info("reaction role: reaction added event received",
		"guild_id", r.GuildID,
		"channel_id", r.ChannelID,
		"message_id", r.MessageID,
		"user_id", r.UserID,
		"emoji", emojiKey,
	)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	roleID, err := h.svc.ResolveReactionForAdd(ctx, r.GuildID, r.MessageID, emojiKey, r.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrReactionNotFound) {
			h.logger.Debug("reaction role: no mapping found for reaction",
				"guild_id", r.GuildID,
				"channel_id", r.ChannelID,
				"message_id", r.MessageID,
				"emoji", emojiKey,
				"user_id", r.UserID,
			)
			return
		}
		if errors.Is(err, domain.ErrUnverifiedForRole) {
			h.logger.Warn("reaction role: user blocked because role requires 18+ verification",
				"guild_id", r.GuildID,
				"channel_id", r.ChannelID,
				"message_id", r.MessageID,
				"emoji", emojiKey,
				"user_id", r.UserID,
			)
			// Automatically strip the reaction if an unverified user tries to claim an 18+ role
			_ = s.MessageReactionRemove(r.ChannelID, r.MessageID, emojiKey, r.UserID)
			return
		}
		if errors.Is(err, domain.ErrProtectedRole) {
			h.logger.Warn("reaction role: blocked assignment of protected role",
				"guild_id", r.GuildID,
				"channel_id", r.ChannelID,
				"message_id", r.MessageID,
				"emoji", emojiKey,
				"user_id", r.UserID,
			)
			_ = s.MessageReactionRemove(r.ChannelID, r.MessageID, emojiKey, r.UserID)
			return
		}
		h.logger.Error("reaction role: error resolving reaction add",
			"error", err,
			"guild_id", r.GuildID,
			"channel_id", r.ChannelID,
			"message_id", r.MessageID,
			"emoji", emojiKey,
			"user_id", r.UserID,
		)
		return
	}

	if err := s.GuildMemberRoleAdd(r.GuildID, r.UserID, roleID); err != nil {
		var restErr *discordgo.RESTError
		if errors.As(err, &restErr) && restErr.Message != nil && restErr.Message.Code == 50013 {
			h.logger.Error("reaction role: failed to grant role due to Discord Role Hierarchy (50013 Missing Permissions). Bot role must be higher than target role in Server Settings -> Roles",
				"error", err,
				"guild_id", r.GuildID,
				"channel_id", r.ChannelID,
				"user_id", r.UserID,
				"role_id", roleID,
			)
		} else {
			h.logger.Error("reaction role: failed to grant reaction role in discord",
				"error", err,
				"guild_id", r.GuildID,
				"channel_id", r.ChannelID,
				"user_id", r.UserID,
				"role_id", roleID,
			)
		}
		return
	}

	h.logger.Info("reaction role: granted role to member successfully",
		"guild_id", r.GuildID,
		"channel_id", r.ChannelID,
		"message_id", r.MessageID,
		"role_id", roleID,
		"user_id", r.UserID,
		"emoji", emojiKey,
	)

	// If the user just reacted and claimed the normal "Ask To DM" role, "DM's Open" role,
	// or "DM's Closed" role, automatically remove the initial join "Ask To DM" role.
	h.removeJoinAskToDMRoleIfNeeded(s, r.GuildID, r.UserID, roleID)
}

// removeJoinAskToDMRoleIfNeeded checks if the granted role is one of the DM preference roles
// ("Ask To DM", "DM's Open", or "DM's Closed") by configured ID or role name, and removes
// the initial join "Ask To DM" role from the member.
func (h *ReactionRoleHandler) removeJoinAskToDMRoleIfNeeded(s *discordgo.Session, guildID, userID, grantedRoleID string) {
	if s == nil || guildID == "" || userID == "" || grantedRoleID == "" {
		return
	}

	isDMPreferenceClaim := false
	if grantedRoleID == h.askToDMRoleID || grantedRoleID == h.dmsOpenRoleID || grantedRoleID == h.dmsClosedRoleID {
		if grantedRoleID != "" {
			isDMPreferenceClaim = true
		}
	}

	roles, _ := s.GuildRoles(guildID)
	var askToDMRoleIDsInGuild []string
	for _, gr := range roles {
		if gr == nil {
			continue
		}
		if gr.ID == grantedRoleID && common.IsDMPreferenceRoleName(gr.Name) {
			isDMPreferenceClaim = true
		}
		if common.NormalizeDMRoleName(gr.Name) == "ask to dm" {
			askToDMRoleIDsInGuild = append(askToDMRoleIDsInGuild, gr.ID)
		}
	}

	if !isDMPreferenceClaim {
		return
	}

	var rolesToRemove []string
	seen := make(map[string]struct{})
	addTarget := func(id string) {
		if id == "" || id == grantedRoleID {
			return
		}
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			rolesToRemove = append(rolesToRemove, id)
		}
	}

	if h.joinAskToDMRoleID != "" {
		addTarget(h.joinAskToDMRoleID)
	} else {
		for _, rID := range askToDMRoleIDsInGuild {
			if rID != h.askToDMRoleID {
				addTarget(rID)
			}
		}
	}

	for _, removeRoleID := range rolesToRemove {
		if err := s.GuildMemberRoleRemove(guildID, userID, removeRoleID); err != nil {
			h.logger.Debug("reaction role: attempted removal of initial Ask To DM role",
				"guild_id", guildID,
				"user_id", userID,
				"removed_role_id", removeRoleID,
				"granted_role_id", grantedRoleID,
				"error", err,
			)
		} else {
			h.logger.Info("reaction role: removed initial Ask To DM role after member claimed DM preference role",
				"guild_id", guildID,
				"user_id", userID,
				"removed_role_id", removeRoleID,
				"granted_role_id", grantedRoleID,
			)
		}
	}
}

// HandleReactionRemove revokes the mapped role when a user removes their reaction.
func (h *ReactionRoleHandler) HandleReactionRemove(s *discordgo.Session, r *discordgo.MessageReactionRemove) {
	if r.GuildID == "" || (s.State.User != nil && r.UserID == s.State.User.ID) {
		return
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(r.UserID)
		defer unlock()
	}

	emojiKey := r.Emoji.APIName()
	h.logger.Info("reaction role: reaction removed event received",
		"guild_id", r.GuildID,
		"channel_id", r.ChannelID,
		"message_id", r.MessageID,
		"user_id", r.UserID,
		"emoji", emojiKey,
	)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	roleID, err := h.svc.ResolveReactionForRemove(ctx, r.GuildID, r.MessageID, emojiKey)
	if err != nil {
		if errors.Is(err, domain.ErrReactionNotFound) {
			h.logger.Debug("reaction role: no mapping found for reaction remove",
				"guild_id", r.GuildID,
				"channel_id", r.ChannelID,
				"message_id", r.MessageID,
				"emoji", emojiKey,
				"user_id", r.UserID,
			)
			return
		}
		h.logger.Error("reaction role: error resolving reaction remove",
			"error", err,
			"guild_id", r.GuildID,
			"channel_id", r.ChannelID,
			"message_id", r.MessageID,
			"emoji", emojiKey,
			"user_id", r.UserID,
		)
		return
	}

	if err := s.GuildMemberRoleRemove(r.GuildID, r.UserID, roleID); err != nil {
		h.logger.Error("reaction role: failed to remove reaction role in discord",
			"error", err,
			"guild_id", r.GuildID,
			"channel_id", r.ChannelID,
			"user_id", r.UserID,
			"role_id", roleID,
		)
		return
	}

	h.logger.Info("reaction role: revoked role from member successfully",
		"guild_id", r.GuildID,
		"channel_id", r.ChannelID,
		"message_id", r.MessageID,
		"role_id", roleID,
		"user_id", r.UserID,
		"emoji", emojiKey,
	)
}

