package temp_voice

import (
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
)

// HandleComponentInteraction processes Request to Join and Accept/Decline buttons.
func (h *TempVoiceHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	customID := i.MessageComponentData().CustomID
	if i.Member == nil || i.Member.User == nil {
		return false
	}
	switch {
	case strings.HasPrefix(customID, tempVCRequestPrefix):
		h.handleRequest(s, i, strings.TrimPrefix(customID, tempVCRequestPrefix))
	case strings.HasPrefix(customID, tempVCAcceptPrefix), strings.HasPrefix(customID, tempVCDeclinePrefix):
		accept := strings.HasPrefix(customID, tempVCAcceptPrefix)
		rest := strings.TrimPrefix(strings.TrimPrefix(customID, tempVCAcceptPrefix), tempVCDeclinePrefix)
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) != 2 {
			return true
		}
		h.handleDecision(s, i, parts[0], parts[1], accept)
	default:
		return false
	}
	return true
}

func (h *TempVoiceHandler) handleRequest(s *discordgo.Session, i *discordgo.InteractionCreate, channelID string) {
	tc, ok := h.svc.Get(channelID)
	if !ok {
		common.RespondEphemeral(s, i, "❌ This voice channel no longer exists.")
		return
	}
	userID := i.Member.User.ID
	if !tc.Locked {
		common.RespondEphemeral(s, i, "This channel is unlocked, so you can simply join it.")
		return
	}
	if userID == tc.OwnerID {
		common.RespondEphemeral(s, i, "You own this channel.")
		return
	}

	key := channelID + ":" + userID
	h.reqMu.Lock()
	if last, seen := h.requests[key]; seen && time.Since(last) < tempVCRequestCooldwn {
		h.reqMu.Unlock()
		common.RespondEphemeral(s, i, "⏱️ You already asked recently. Please wait a moment.")
		return
	}
	h.requests[key] = time.Now()
	for k, t := range h.requests {
		if time.Since(t) > 10*tempVCRequestCooldwn {
			delete(h.requests, k)
		}
	}
	h.reqMu.Unlock()

	_, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:         fmt.Sprintf("🙋 <@%s> would like to join, <@%s>.", userID, tc.OwnerID),
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{tc.OwnerID}},
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{Label: "Accept", Style: discordgo.SuccessButton, CustomID: tempVCAcceptPrefix + channelID + ":" + userID},
				discordgo.Button{Label: "Decline", Style: discordgo.DangerButton, CustomID: tempVCDeclinePrefix + channelID + ":" + userID},
			}},
		},
	})
	if err != nil {
		h.logger.Warn("temp voice: could not post join request", "channel_id", channelID, "error", err)
		common.RespondEphemeral(s, i, "❌ Could not send your request.")
		return
	}
	common.RespondEphemeral(s, i, "📨 Request sent to the Channel Owner.")
}

func (h *TempVoiceHandler) handleDecision(s *discordgo.Session, i *discordgo.InteractionCreate, channelID, userID string, accept bool) {
	tc, ok := h.svc.Get(channelID)
	if !ok {
		common.RespondEphemeral(s, i, "❌ This voice channel no longer exists.")
		return
	}
	callerID := i.Member.User.ID
	isAdmin := i.Member.Permissions&discordgo.PermissionAdministrator != 0
	if !isAdmin && (callerID != tc.OwnerID || h.svc.IsBanned(callerID)) {
		common.RespondEphemeral(s, i, "❌ Only the Channel Owner can answer join requests.")
		return
	}

	text := fmt.Sprintf("❌ <@%s>'s request was declined by <@%s>.", userID, callerID)
	if accept {
		if err := h.updateOverwrite(s, channelID, userID, discordgo.PermissionOverwriteTypeMember, tempVCMemberAllow, 0, discordgo.PermissionVoiceConnect); err != nil {
			common.RespondEphemeral(s, i, "❌ Could not grant access.")
			return
		}
		text = fmt.Sprintf("✅ <@%s> was let in by <@%s>.", userID, callerID)
	}
	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{
			Content:         text,
			Components:      []discordgo.MessageComponent{},
			AllowedMentions: &discordgo.MessageAllowedMentions{},
		},
	})
}

func (h *TempVoiceHandler) removeFromChannel(s *discordgo.Session, guildID, channelID, userID string) {
	if h.isInChannel(s, guildID, channelID, userID) {
		_ = s.GuildMemberMove(guildID, userID, nil)
	}
}

func (h *TempVoiceHandler) isInChannel(s *discordgo.Session, guildID, channelID, userID string) bool {
	vs, err := s.State.VoiceState(guildID, userID)
	return err == nil && vs.ChannelID == channelID
}

func (h *TempVoiceHandler) hasAdmin(s *discordgo.Session, guildID, channelID, userID string) bool {
	if g, err := s.State.Guild(guildID); err == nil && g.OwnerID == userID {
		return true
	}
	perms, err := s.UserChannelPermissions(userID, channelID)
	return err == nil && perms&discordgo.PermissionAdministrator != 0
}

// canOwn reports whether a member may own a temp channel (non-bot, not restricted, Level 2+ or Server Owner).
func (h *TempVoiceHandler) canOwn(s *discordgo.Session, guildID, channelID, userID string) bool {
	member, err := s.State.Member(guildID, userID)
	if err != nil {
		if member, err = s.GuildMember(guildID, userID); err != nil {
			return false
		}
	}
	if member.User != nil && member.User.Bot {
		return false
	}
	if h.hasAdmin(s, guildID, channelID, userID) {
		return true
	}
	return !h.svc.IsBanned(userID) && h.svc.HasLevelAccess(member.Roles)
}

// updateOverwrite sets allow/deny bits on a target after clearing the `clear` bits.
func (h *TempVoiceHandler) updateOverwrite(s *discordgo.Session, channelID, targetID string, typ discordgo.PermissionOverwriteType, allow, deny, clear int64) error {
	ch, err := s.State.Channel(channelID)
	if err != nil {
		if ch, err = s.Channel(channelID); err != nil {
			return err
		}
	}
	var curAllow, curDeny int64
	for _, ow := range ch.PermissionOverwrites {
		if ow.ID == targetID {
			curAllow, curDeny = ow.Allow, ow.Deny
			break
		}
	}
	newAllow := (curAllow &^ clear) | allow
	newDeny := (curDeny &^ clear) | deny
	if newAllow == 0 && newDeny == 0 {
		return s.ChannelPermissionDelete(channelID, targetID)
	}
	return s.ChannelPermissionSet(channelID, targetID, typ, newAllow, newDeny)
}

// withOverwriteBits returns the overwrite list with the target's bits merged in.
func withOverwriteBits(list []*discordgo.PermissionOverwrite, id string, typ discordgo.PermissionOverwriteType, allow, deny, clear int64) []*discordgo.PermissionOverwrite {
	for _, ow := range list {
		if ow.ID == id {
			ow.Allow = (ow.Allow &^ clear) | allow
			ow.Deny = (ow.Deny &^ clear) | deny
			return list
		}
	}
	return append(list, &discordgo.PermissionOverwrite{ID: id, Type: typ, Allow: allow, Deny: deny})
}

// voiceMembers lists user IDs in a voice channel; ok is false when guild state is unavailable.
func voiceMembers(s *discordgo.Session, guildID, channelID string) ([]string, bool) {
	g, err := s.State.Guild(guildID)
	if err != nil || g == nil {
		return nil, false
	}
	s.State.RLock()
	defer s.State.RUnlock()
	var ids []string
	for _, vs := range g.VoiceStates {
		if vs.ChannelID == channelID {
			ids = append(ids, vs.UserID)
		}
	}
	return ids, true
}

func tempVCDefaultName(m *discordgo.Member) string {
	name := m.Nick
	if name == "" && m.User != nil {
		name = m.User.GlobalName
		if name == "" {
			name = m.User.Username
		}
	}
	if name == "" {
		name = "Member"
	}
	suffix := "'s Room"
	runes := []rune(name)
	if max := tempVCMaxNameLen - len([]rune(suffix)); len(runes) > max {
		runes = runes[:max]
	}
	return string(runes) + suffix
}

