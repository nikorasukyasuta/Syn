package points

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
)

const (
	nsfwDenyPermissions = int64(
		discordgo.PermissionViewChannel |
			discordgo.PermissionSendMessages |
			discordgo.PermissionVoiceConnect,
	)

	nsfwLevel2AllowPermissions = int64(
		discordgo.PermissionViewChannel |
			discordgo.PermissionSendMessages |
			discordgo.PermissionReadMessageHistory |
			discordgo.PermissionAttachFiles |
			discordgo.PermissionEmbedLinks |
			discordgo.PermissionAddReactions |
			discordgo.PermissionUseExternalEmojis,
	)

	nsfwStaffAllowPermissions = int64(
		discordgo.PermissionViewChannel |
			discordgo.PermissionSendMessages |
			discordgo.PermissionReadMessageHistory |
			discordgo.PermissionManageMessages |
			discordgo.PermissionAttachFiles |
			discordgo.PermissionEmbedLinks |
			discordgo.PermissionAddReactions |
			discordgo.PermissionUseExternalEmojis,
	)
)

// HandleNSFWChannelCommand routes the dedicated Server Staff-only /nsfw-channel slash command
// (lock, unlock, status).
func (h *PointsHandler) HandleNSFWChannelCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	h.svc.SetDiscord(s)
	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		common.RespondEphemeral(s, i, "Usage: `/nsfw-channel lock | unlock | status`")
		return
	}

	sub := cmdData.Options[0]
	opts := common.OptionsToMap(sub.Options)
	targetChID := i.ChannelID
	if ch := common.ResolveTargetChannel(s, cmdData, opts["channel"]); ch != nil && ch.ID != "" {
		targetChID = ch.ID
	}

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	switch sub.Name {
	case "lock":
		h.executeNSFWLock(s, i, guildID, targetChID)
	case "unlock":
		h.executeNSFWUnlock(s, i, guildID, targetChID)
	case "status":
		h.executeNSFWStatus(s, i, guildID, targetChID)
	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown `/nsfw-channel` subcommand: `%s`", sub.Name))
	}
}

func (h *PointsHandler) handleStaffNSFWChannel(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	sub *discordgo.ApplicationCommandInteractionDataOption,
) {
	opts := common.OptionsToMap(sub.Options)
	targetChID := i.ChannelID
	if ch := common.ResolveTargetChannel(s, cmdData, opts["channel"]); ch != nil && ch.ID != "" {
		targetChID = ch.ID
	}

	action := "lock"
	if actOpt, ok := opts["action"]; ok && strings.TrimSpace(actOpt.StringValue()) != "" {
		action = strings.ToLower(strings.TrimSpace(actOpt.StringValue()))
	}

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	switch action {
	case "lock":
		h.executeNSFWLock(s, i, guildID, targetChID)
	case "unlock":
		h.executeNSFWUnlock(s, i, guildID, targetChID)
	case "status":
		h.executeNSFWStatus(s, i, guildID, targetChID)
	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown action: `%s`", action))
	}
}

func (h *PointsHandler) executeNSFWLock(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID, channelID string,
) {
	if channelID == "" {
		common.RespondEphemeral(s, i, "❌ Could not resolve the target channel.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	level2RoleID, err := h.LockNSFWGalleryChannel(ctx, s, guildID, channelID)
	if err != nil {
		h.logger.Error("failed to lock NSFW/gallery channel behind Level 2",
			"guild_id", guildID,
			"channel_id", channelID,
			"error", err,
		)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to lock <#%s> behind Level 2: %v", channelID, err))
		return
	}

	embed := &discordgo.MessageEmbed{
		Title: "🔞 NSFW / Gallery Channel Locked • Level 2 Required",
		Description: fmt.Sprintf(
			"<#%s> is now marked as an **18+ NSFW / Gallery** channel and locked behind **🎙️ Level 2 — The Socialite**.",
			channelID,
		),
		Color: 0x9B59B6,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Channel",
				Value:  fmt.Sprintf("<#%s>", channelID),
				Inline: true,
			},
			{
				Name:   "Discord 18+ NSFW Flag",
				Value:  "🔞 **Enabled**",
				Inline: true,
			},
			{
				Name:   "Required Community Role",
				Value:  fmt.Sprintf("<@&%s> (`100+ Points`)", level2RoleID),
				Inline: true,
			},
			{
				Name: "Access & Verification Rules",
				Value: "• **Level 2 — The Socialite (`100 PTS`)** is required to view and post in this channel.\n" +
					"• **18+ Age & ID Verification** is strictly enforced — members only receive their Level 2+ Discord role once they are 18+ ID Verified.\n" +
					"• `@everyone`, Unverified, Spammer, and Level 1-only members are denied access.",
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Community Points & Level System",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	respondEphemeralEmbeds(s, i, []*discordgo.MessageEmbed{embed})
}

func (h *PointsHandler) executeNSFWUnlock(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID, channelID string,
) {
	if channelID == "" {
		common.RespondEphemeral(s, i, "❌ Could not resolve the target channel.")
		return
	}

	if err := h.UnlockNSFWGalleryChannel(s, guildID, channelID); err != nil {
		h.logger.Error("failed to unlock Level 2 NSFW/gallery channel",
			"guild_id", guildID,
			"channel_id", channelID,
			"error", err,
		)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to remove Level 2 lock from <#%s>: %v", channelID, err))
		return
	}

	common.RespondEphemeral(s, i, fmt.Sprintf("🔓 Removed the **Level 2 — The Socialite** channel lock from <#%s>.", channelID))
}

func (h *PointsHandler) executeNSFWStatus(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID, channelID string,
) {
	ch, err := s.Channel(channelID)
	if err != nil || ch == nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to inspect <#%s>: %v", channelID, err))
		return
	}

	pCfg := h.svc.Config()
	level2RoleID := strings.TrimSpace(pCfg.Level2RoleID)
	if level2RoleID == "" && h.cfg != nil {
		level2RoleID = strings.TrimSpace(h.cfg.Level2RoleID)
	}

	everyoneDenied := false
	level2Allowed := false
	for _, ow := range ch.PermissionOverwrites {
		if ow == nil {
			continue
		}
		if ow.ID == guildID && (ow.Deny&discordgo.PermissionViewChannel) != 0 {
			everyoneDenied = true
		}
		if level2RoleID != "" && ow.ID == level2RoleID && (ow.Allow&discordgo.PermissionViewChannel) != 0 {
			level2Allowed = true
		}
	}

	nsfwStatus := "⚪ Disabled"
	if ch.NSFW {
		nsfwStatus = "🔞 Enabled"
	}

	lockStatus := "🔓 Unlocked"
	color := 0x95A5A6
	if ch.NSFW && everyoneDenied && level2Allowed {
		lockStatus = "🔒 Locked behind **🎙️ Level 2 — The Socialite** (& 18+ ID Verified)"
		color = 0x2ECC71
	} else if level2Allowed {
		lockStatus = "⚠️ Partial (Level 2 allowed, check `@everyone` or NSFW flag)"
		color = 0xF59E0B
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🔍 NSFW / Gallery Channel Lock Status",
		Description: fmt.Sprintf("Inspection for <#%s>:", channelID),
		Color:       color,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Level 2 Gate Status",
				Value:  lockStatus,
				Inline: false,
			},
			{
				Name:   "Discord 18+ NSFW Flag",
				Value:  nsfwStatus,
				Inline: true,
			},
			{
				Name:   "Level 2 Role",
				Value:  formatRoleMention(level2RoleID),
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Community Points & Level System",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	respondEphemeralEmbeds(s, i, []*discordgo.MessageEmbed{embed})
}

// LockNSFWGalleryChannel marks the target channel as NSFW (18+) and configures its permission
// overwrites so that @everyone, Unverified, Spammer, and Level 1-only members cannot view it,
// while Level 2 — The Socialite (which requires 18+ ID Verification + 100 Points) and Server Staff
// have full view and media/posting access.
func (h *PointsHandler) LockNSFWGalleryChannel(
	ctx context.Context,
	s *discordgo.Session,
	guildID, channelID string,
) (string, error) {
	if s == nil {
		return "", fmt.Errorf("discord session is required")
	}
	guildID = strings.TrimSpace(guildID)
	if guildID == "" && h.cfg != nil {
		guildID = strings.TrimSpace(h.cfg.GuildID)
	}
	channelID = strings.TrimSpace(channelID)
	if guildID == "" || channelID == "" {
		return "", fmt.Errorf("guild_id and channel_id are required")
	}

	pCfg := h.svc.Config()
	if pCfg.GuildID == "" {
		pCfg.GuildID = guildID
	}
	if strings.TrimSpace(pCfg.Level2RoleID) == "" {
		h.resolveOrCreateLevelRoles(s, guildID, &pCfg, true)
		_ = h.svc.UpdateConfig(ctx, pCfg)
	}

	level2RoleID := strings.TrimSpace(pCfg.Level2RoleID)
	if level2RoleID == "" {
		return "", fmt.Errorf("could not resolve or create the Level 2 — The Socialite role")
	}

	var existingOverwrites []*discordgo.PermissionOverwrite
	if ch, err := s.Channel(channelID); err == nil && ch != nil {
		existingOverwrites = ch.PermissionOverwrites
	}

	overwrites := h.buildNSFWLevel2Overwrites(guildID, pCfg, level2RoleID, existingOverwrites)
	nsfw := true

	if _, err := s.ChannelEditComplex(channelID, &discordgo.ChannelEdit{
		NSFW:                 &nsfw,
		PermissionOverwrites: overwrites,
	}); err != nil {
		return "", fmt.Errorf("updating channel NSFW and Level 2 permission overwrites: %w", err)
	}

	return level2RoleID, nil
}

// UnlockNSFWGalleryChannel removes the Level 2 permission overwrite from the channel and restores
// standard verified member visibility if configured.
func (h *PointsHandler) UnlockNSFWGalleryChannel(
	s *discordgo.Session,
	guildID, channelID string,
) error {
	if s == nil {
		return fmt.Errorf("discord session is required")
	}
	pCfg := h.svc.Config()
	level2RoleID := strings.TrimSpace(pCfg.Level2RoleID)
	if level2RoleID == "" && h.cfg != nil {
		level2RoleID = strings.TrimSpace(h.cfg.Level2RoleID)
	}

	if level2RoleID != "" {
		_ = s.ChannelPermissionDelete(channelID, level2RoleID)
	}
	if level1RoleID := strings.TrimSpace(pCfg.Level1RoleID); level1RoleID != "" {
		_ = s.ChannelPermissionDelete(channelID, level1RoleID)
	}

	// If an ID Verified role is configured, restore its ViewChannel permission on the NSFW channel
	if h.cfg != nil {
		restoreRole := strings.TrimSpace(h.cfg.IDVerifiedRoleID)
		if restoreRole == "" {
			restoreRole = strings.TrimSpace(h.cfg.VerifiedRoleID)
		}
		if restoreRole != "" {
			_ = s.ChannelPermissionSet(
				channelID,
				restoreRole,
				discordgo.PermissionOverwriteTypeRole,
				nsfwLevel2AllowPermissions,
				0,
			)
		}
	}
	return nil
}

func (h *PointsHandler) buildNSFWLevel2Overwrites(
	guildID string,
	pCfg domain.PointsConfig,
	level2RoleID string,
	existing []*discordgo.PermissionOverwrite,
) []*discordgo.PermissionOverwrite {
	byID := make(map[string]*discordgo.PermissionOverwrite, len(existing)+8)
	var order []string

	upsert := func(id string, owType discordgo.PermissionOverwriteType, allow, deny int64) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, exists := byID[id]; !exists {
			order = append(order, id)
		}
		byID[id] = &discordgo.PermissionOverwrite{
			ID:    id,
			Type:  owType,
			Allow: allow,
			Deny:  deny,
		}
	}

	// Preserve unrelated existing overwrites (e.g. bot/member-specific overwrites),
	// but strip ViewChannel Allow from general Verified/IDVerified/Level1 roles so they cannot
	// bypass the Level 2 requirement via Discord's OR overwrite evaluation.
	stripViewAllowRoles := map[string]bool{}
	if pCfg.Level1RoleID != "" {
		stripViewAllowRoles[strings.TrimSpace(pCfg.Level1RoleID)] = true
	}
	if h.cfg != nil {
		if h.cfg.VerifiedRoleID != "" {
			stripViewAllowRoles[strings.TrimSpace(h.cfg.VerifiedRoleID)] = true
		}
		if h.cfg.IDVerifiedRoleID != "" {
			stripViewAllowRoles[strings.TrimSpace(h.cfg.IDVerifiedRoleID)] = true
		}
	}

	for _, ow := range existing {
		if ow == nil || strings.TrimSpace(ow.ID) == "" {
			continue
		}
		allow := ow.Allow
		deny := ow.Deny
		if stripViewAllowRoles[ow.ID] {
			allow &^= discordgo.PermissionViewChannel
			if allow == 0 && deny == 0 {
				continue
			}
		}
		upsert(ow.ID, ow.Type, allow, deny)
	}

	// 1. Deny @everyone ViewChannel, SendMessages, Connect
	upsert(guildID, discordgo.PermissionOverwriteTypeRole, 0, nsfwDenyPermissions)

	// 2. Deny Unverified and Spammer roles explicitly
	if h.cfg != nil {
		if h.cfg.UnverifiedRoleID != "" {
			upsert(h.cfg.UnverifiedRoleID, discordgo.PermissionOverwriteTypeRole, 0, nsfwDenyPermissions)
		}
		if h.cfg.SpammerRoleID != "" {
			upsert(h.cfg.SpammerRoleID, discordgo.PermissionOverwriteTypeRole, 0, nsfwDenyPermissions)
		}
	}

	// 3. Grant Level 2 — The Socialite full view, message, and gallery attachment access
	// (Remember: Level 2+ roles are only assigned to members who are also 18+ ID Verified)
	upsert(level2RoleID, discordgo.PermissionOverwriteTypeRole, nsfwLevel2AllowPermissions, 0)

	// 4. Grant Server Staff full access and moderation permissions
	if h.cfg != nil {
		for _, staffRoleID := range h.cfg.TicketStaffRoleIDs() {
			if staffRoleID != "" {
				upsert(staffRoleID, discordgo.PermissionOverwriteTypeRole, nsfwStaffAllowPermissions, 0)
			}
		}
	}

	result := make([]*discordgo.PermissionOverwrite, 0, len(order))
	for _, id := range order {
		if ow, ok := byID[id]; ok {
			result = append(result, ow)
		}
	}
	return result
}
