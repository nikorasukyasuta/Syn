package temp_voice

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// Init restores tracked channels, then removes empty/missing ones now and periodically.
func (h *TempVoiceHandler) Init(ctx context.Context, s *discordgo.Session, guildID string) error {
	if _, err := h.svc.Load(ctx, guildID); err != nil {
		return err
	}
	go func() {
		// Guild state arrives asynchronously after the gateway connects.
		for i := 0; i < 30; i++ {
			if g, err := s.State.Guild(guildID); err == nil && g != nil {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
		ticker := time.NewTicker(tempVCSweepInterval)
		defer ticker.Stop()
		for {
			h.sweep(ctx, s, guildID)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

func (h *TempVoiceHandler) sweep(ctx context.Context, s *discordgo.Session, guildID string) {
	for _, tc := range h.svc.List() {
		if time.Since(tc.CreatedAt) < tempVCCreationGrace {
			continue
		}
		if _, err := s.State.Channel(tc.ChannelID); err != nil {
			if rmErr := h.svc.Remove(ctx, tc.ChannelID); rmErr != nil {
				h.logger.Warn("failed removing stale temp voice record", "channel_id", tc.ChannelID, "error", rmErr)
			}
			continue
		}
		if members, ok := voiceMembers(s, guildID, tc.ChannelID); ok && len(members) == 0 {
			h.destroy(ctx, s, tc.ChannelID)
		}
	}
}

// HandleVoiceStateUpdate creates channels from the Create VC channel and cleans up empty ones.
func (h *TempVoiceHandler) HandleVoiceStateUpdate(s *discordgo.Session, v *discordgo.VoiceStateUpdate) {
	if v == nil || v.VoiceState == nil || v.GuildID != h.cfg.GuildID {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if v.BeforeUpdate != nil && v.BeforeUpdate.ChannelID != "" && v.BeforeUpdate.ChannelID != v.ChannelID {
		h.onLeave(ctx, s, v.BeforeUpdate.ChannelID, v.UserID)
	}
	if v.ChannelID != "" && v.ChannelID == h.cfg.TempVCCreateChannelID && (v.BeforeUpdate == nil || v.BeforeUpdate.ChannelID != v.ChannelID) {
		h.onJoinCreate(ctx, s, v)
	}
}

func (h *TempVoiceHandler) onLeave(ctx context.Context, s *discordgo.Session, channelID, userID string) {
	tc, ok := h.svc.Get(channelID)
	if !ok {
		return
	}
	members, known := voiceMembers(s, tc.GuildID, channelID)
	if !known {
		return
	}
	if len(members) == 0 {
		h.destroy(ctx, s, channelID)
		return
	}
	if tc.OwnerID != userID {
		return
	}

	// Hand the room to the next eligible member; otherwise it stays claimable via /vc claim.
	for _, id := range members {
		if h.canOwn(s, tc.GuildID, channelID, id) {
			h.assignOwner(ctx, s, tc, id)
			_, _ = s.ChannelMessageSend(channelID, fmt.Sprintf("👑 <@%s> left, so <@%s> is now the Channel Owner.", userID, id))
			return
		}
	}
}

func (h *TempVoiceHandler) onJoinCreate(ctx context.Context, s *discordgo.Session, v *discordgo.VoiceStateUpdate) {
	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(v.UserID)
		defer unlock()
	}

	member := v.Member
	if member == nil {
		var err error
		if member, err = s.GuildMember(v.GuildID, v.UserID); err != nil {
			h.logger.Warn("temp voice: could not resolve member", "user_id", v.UserID, "error", err)
			return
		}
	}
	if member.User != nil && member.User.Bot {
		return
	}

	if existing, ok := h.svc.GetByOwner(v.GuildID, v.UserID); ok {
		if _, err := s.State.Channel(existing.ChannelID); err == nil {
			_ = s.GuildMemberMove(v.GuildID, v.UserID, &existing.ChannelID)
			return
		}
		_ = h.svc.Remove(ctx, existing.ChannelID)
	}

	isAdmin := h.hasAdmin(s, v.GuildID, h.cfg.TempVCCreateChannelID, v.UserID)
	if !isAdmin {
		switch {
		case h.svc.IsBanned(v.UserID):
			h.rejectCreate(s, v, "Your ability to create temporary voice channels has been removed by the Server Owners.")
			return
		case !h.svc.HasLevelAccess(member.Roles):
			h.rejectCreate(s, v, "Creating and managing your own temporary lockable voice channel unlocks at **👑 Level 4 — The Inner Circle** (`600 points`). You can still use the community voice channels once you reach **🎙️ Level 2 — The Socialite**.")
			return
		}
	}

	createCh, err := s.State.Channel(h.cfg.TempVCCreateChannelID)
	if err != nil {
		createCh, err = s.Channel(h.cfg.TempVCCreateChannelID)
		if err != nil {
			h.logger.Error("temp voice: create channel not found", "channel_id", h.cfg.TempVCCreateChannelID, "error", err)
			return
		}
	}

	// Inherit the category's permissions (an explicit overwrite list disables category sync).
	var overwrites []*discordgo.PermissionOverwrite
	if createCh.ParentID != "" {
		if parent, perr := s.State.Channel(createCh.ParentID); perr == nil {
			for _, ow := range parent.PermissionOverwrites {
				cp := *ow
				overwrites = append(overwrites, &cp)
			}
		}
	}
	overwrites = withOverwriteBits(overwrites, v.UserID, discordgo.PermissionOverwriteTypeMember, tempVCMemberAllow, 0, 0)

	newCh, err := s.GuildChannelCreateComplex(v.GuildID, discordgo.GuildChannelCreateData{
		Name:                 tempVCDefaultName(member),
		Type:                 discordgo.ChannelTypeGuildVoice,
		ParentID:             createCh.ParentID,
		Bitrate:              createCh.Bitrate,
		PermissionOverwrites: overwrites,
	})
	if err != nil {
		h.logger.Error("temp voice: failed to create channel", "user_id", v.UserID, "error", err)
		return
	}

	if err := h.svc.Track(ctx, newCh.ID, v.GuildID, v.UserID); err != nil {
		h.logger.Error("temp voice: failed to track channel", "channel_id", newCh.ID, "error", err)
		_, _ = s.ChannelDelete(newCh.ID)
		return
	}

	if err := s.GuildMemberMove(v.GuildID, v.UserID, &newCh.ID); err != nil {
		h.logger.Warn("temp voice: could not move owner into new channel", "channel_id", newCh.ID, "error", err)
		h.destroy(ctx, s, newCh.ID)
		return
	}

	h.postPanel(s, newCh.ID, v.UserID)
	h.logger.Info("temporary voice channel created", "channel_id", newCh.ID, "owner_id", v.UserID)
}

func (h *TempVoiceHandler) rejectCreate(s *discordgo.Session, v *discordgo.VoiceStateUpdate, msg string) {
	_ = s.GuildMemberMove(v.GuildID, v.UserID, nil)
	if dm, err := s.UserChannelCreate(v.UserID); err == nil {
		_, _ = s.ChannelMessageSend(dm.ID, "🔇 "+msg)
	}
}

func (h *TempVoiceHandler) postPanel(s *discordgo.Session, channelID, ownerID string) {
	embed := &discordgo.MessageEmbed{
		Title: "🎙️ Temporary Voice Channel",
		Description: fmt.Sprintf("<@%s> owns this room and can manage it with `/vc`:\n"+
			"`rename` · `limit` · `lock` / `unlock` · `permit` / `deny` · `kick` · `transfer`\n\n"+
			"This channel is deleted once everyone leaves. If it is locked, use **Request to Join** below.\n\n"+
			"Owning a room gives control of the room, not authority over the people in it. "+
			"All server rules and members' boundaries still apply here, and Server Owners keep access at all times.\n"+
			"Please respect the privacy and consent of others in this channel. Server Mods and Admins retain oversight to ensure rules are followed.", ownerID),
		Color: 0x5865F2,
	}
	_, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{embed},
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "Request to Join", Emoji: &discordgo.ComponentEmoji{Name: "🙋"}, Style: discordgo.SecondaryButton, CustomID: tempVCRequestPrefix + channelID},
			}},
		},
	})
	if err != nil {
		h.logger.Warn("temp voice: could not post control panel", "channel_id", channelID, "error", err)
	}
}

// assignOwner transfers ownership and swaps the per-member owner overwrite.
func (h *TempVoiceHandler) assignOwner(ctx context.Context, s *discordgo.Session, tc *domain.TempVoiceChannel, newOwnerID string) {
	if err := h.svc.SetOwner(ctx, tc.ChannelID, newOwnerID); err != nil {
		h.logger.Warn("temp voice: failed to persist new owner", "channel_id", tc.ChannelID, "error", err)
		return
	}
	if err := h.updateOverwrite(s, tc.ChannelID, newOwnerID, discordgo.PermissionOverwriteTypeMember, tempVCMemberAllow, 0, discordgo.PermissionVoiceConnect); err != nil {
		h.logger.Warn("temp voice: failed to grant owner access", "channel_id", tc.ChannelID, "error", err)
	}
	if tc.OwnerID != "" && tc.OwnerID != newOwnerID {
		if err := s.ChannelPermissionDelete(tc.ChannelID, tc.OwnerID); err != nil {
			h.logger.Debug("temp voice: could not drop previous owner overwrite", "channel_id", tc.ChannelID, "error", err)
		}
	}
}

func (h *TempVoiceHandler) destroy(ctx context.Context, s *discordgo.Session, channelID string) {
	if _, err := s.ChannelDelete(channelID); err != nil {
		var restErr *discordgo.RESTError
		if !errors.As(err, &restErr) || restErr.Message == nil || restErr.Message.Code != discordgo.ErrCodeUnknownChannel {
			h.logger.Warn("temp voice: failed to delete channel", "channel_id", channelID, "error", err)
			return
		}
	}
	if err := h.svc.Remove(ctx, channelID); err != nil {
		h.logger.Warn("temp voice: failed to remove record", "channel_id", channelID, "error", err)
	}
	h.logger.Info("temporary voice channel deleted", "channel_id", channelID)
}

