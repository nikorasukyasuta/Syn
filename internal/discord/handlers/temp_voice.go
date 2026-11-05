package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
	"sync"
)

const (
	tempVCRequestPrefix = "tvc_req:"
	tempVCAcceptPrefix  = "tvc_ok:"
	tempVCDeclinePrefix = "tvc_no:"

	tempVCSweepInterval  = time.Minute
	tempVCCreationGrace  = 30 * time.Second
	tempVCRequestCooldwn = 60 * time.Second
	tempVCMaxNameLen     = 100
	tempVCMaxLimit       = 99

	tempVCMemberAllow = discordgo.PermissionViewChannel | discordgo.PermissionVoiceConnect
)

// TempVoiceCommandDefinition returns the /vc slash command specification.
func TempVoiceCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false
	channelOpt := &discordgo.ApplicationCommandOption{
		Name:         "channel",
		Description:  "[Server Owner only] Target a different temporary voice channel",
		Type:         discordgo.ApplicationCommandOptionChannel,
		ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildVoice},
	}
	userOpt := func(desc string) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{
			Name:        "member",
			Description: desc,
			Type:        discordgo.ApplicationCommandOptionUser,
			Required:    true,
		}
	}
	sub := func(name, desc string, opts ...*discordgo.ApplicationCommandOption) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{
			Name:        name,
			Description: desc,
			Type:        discordgo.ApplicationCommandOptionSubCommand,
			Options:     opts,
		}
	}
	minLimit := 0.0

	return &discordgo.ApplicationCommand{
		Name:         "vc",
		Description:  "Manage your temporary/private voice channel",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			sub("rename", "Rename your voice channel",
				&discordgo.ApplicationCommandOption{Name: "name", Description: "New channel name", Type: discordgo.ApplicationCommandOptionString, Required: true, MaxLength: tempVCMaxNameLen},
				channelOpt),
			sub("limit", "Set the user limit (0 = unlimited)",
				&discordgo.ApplicationCommandOption{Name: "count", Description: "Maximum members (0-99)", Type: discordgo.ApplicationCommandOptionInteger, Required: true, MinValue: &minLimit, MaxValue: tempVCMaxLimit},
				channelOpt),
			sub("lock", "Lock your channel so only permitted members can join", channelOpt),
			sub("unlock", "Unlock your channel so anyone can join", channelOpt),
			sub("permit", "Allow a member to join (even while locked)", userOpt("Member to permit"), channelOpt),
			sub("deny", "Block a member from joining and remove them if present", userOpt("Member to deny"), channelOpt),
			sub("kick", "Remove a member from your voice channel", userOpt("Member to remove"), channelOpt),
			sub("transfer", "Transfer channel ownership to another member", userOpt("New owner"), channelOpt),
			sub("claim", "Claim ownership of the channel you are in when the owner has left"),
			sub("delete", "[Server Owner only] Delete a temporary voice channel", channelOpt),
			sub("ban", "[Server Owner only] Remove a member's ability to create/manage voice channels", userOpt("Member to bar")),
			sub("unban", "[Server Owner only] Restore a member's ability to create/manage voice channels", userOpt("Member to restore")),
		},
	}
}

// TempVoiceHandler manages temporary/private voice channels: creation, owner controls,
// request-to-join, automatic cleanup and Server Owner overrides.
type TempVoiceHandler struct {
	svc     *service.TempVoiceService
	cfg     *config.Config
	lockMgr *syncutil.UserLockManager
	logger  *slog.Logger

	reqMu    sync.Mutex
	requests map[string]time.Time
}

// NewTempVoiceHandler constructs a TempVoiceHandler.
func NewTempVoiceHandler(svc *service.TempVoiceService, cfg *config.Config, lockMgr *syncutil.UserLockManager, logger *slog.Logger) *TempVoiceHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &TempVoiceHandler{
		svc:      svc,
		cfg:      cfg,
		lockMgr:  lockMgr,
		logger:   logger,
		requests: make(map[string]time.Time),
	}
}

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
			h.rejectCreate(s, v, "Creating your own temporary voice channel unlocks at **Level 2**. You can still use the normal server voice channels in the meantime.")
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

// HandleTempVoiceCommand routes /vc subcommands.
func (h *TempVoiceHandler) HandleTempVoiceCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || i.Member.User == nil {
		return
	}
	data := i.ApplicationCommandData()
	if len(data.Options) == 0 {
		respondEphemeral(s, i, "Use one of the `/vc` subcommands.")
		return
	}
	sub := data.Options[0]
	opts := make(map[string]*discordgo.ApplicationCommandInteractionDataOption, len(sub.Options))
	for _, o := range sub.Options {
		opts[o.Name] = o
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	callerID := i.Member.User.ID
	isAdmin := i.Member.Permissions&discordgo.PermissionAdministrator != 0

	switch sub.Name {
	case "ban", "unban":
		if !isAdmin {
			respondEphemeral(s, i, "❌ Only Server Owners can do that.")
			return
		}
		target := opts["member"].UserValue(s)
		if sub.Name == "ban" {
			if err := h.svc.Ban(ctx, i.GuildID, target.ID, callerID); err != nil {
				respondEphemeral(s, i, "❌ Failed to update the restriction.")
				return
			}
			respondEphemeral(s, i, fmt.Sprintf("🚫 <@%s> can no longer create or manage temporary voice channels.", target.ID))
		} else {
			if err := h.svc.Unban(ctx, i.GuildID, target.ID); err != nil {
				respondEphemeral(s, i, "❌ Failed to update the restriction.")
				return
			}
			respondEphemeral(s, i, fmt.Sprintf("✅ <@%s> can create temporary voice channels again.", target.ID))
		}
		return
	case "claim":
		h.handleClaim(ctx, s, i)
		return
	}

	tc, ok := h.resolveTarget(s, i, opts, isAdmin)
	if !ok {
		return
	}
	chID := tc.ChannelID

	switch sub.Name {
	case "rename":
		name := strings.TrimSpace(opts["name"].StringValue())
		if name == "" || len([]rune(name)) > tempVCMaxNameLen {
			respondEphemeral(s, i, "❌ Name must be between 1 and 100 characters.")
			return
		}
		if _, err := s.ChannelEditComplex(chID, &discordgo.ChannelEdit{Name: name}); err != nil {
			respondEphemeral(s, i, "❌ Could not rename the channel (Discord limits renames to 2 per 10 minutes).")
			return
		}
		respondEphemeral(s, i, fmt.Sprintf("✅ Renamed to **%s**.", name))

	case "limit":
		n := opts["count"].IntValue()
		if n < 0 || n > tempVCMaxLimit {
			respondEphemeral(s, i, "❌ Limit must be between 0 and 99.")
			return
		}
		// ChannelEdit drops a zero limit (omitempty), so patch the field directly.
		_, err := s.RequestWithBucketID("PATCH", discordgo.EndpointChannel(chID), map[string]any{"user_limit": n}, discordgo.EndpointChannel(chID))
		if err != nil {
			respondEphemeral(s, i, "❌ Could not change the user limit.")
			return
		}
		if n == 0 {
			respondEphemeral(s, i, "✅ User limit removed.")
		} else {
			respondEphemeral(s, i, fmt.Sprintf("✅ User limit set to **%d**.", n))
		}

	case "lock", "unlock":
		lock := sub.Name == "lock"
		var err error
		if lock {
			err = h.updateOverwrite(s, chID, i.GuildID, discordgo.PermissionOverwriteTypeRole, 0, discordgo.PermissionVoiceConnect, discordgo.PermissionVoiceConnect)
		} else {
			err = h.updateOverwrite(s, chID, i.GuildID, discordgo.PermissionOverwriteTypeRole, 0, 0, discordgo.PermissionVoiceConnect)
		}
		if err != nil {
			respondEphemeral(s, i, "❌ Could not update channel permissions.")
			return
		}
		_ = h.svc.SetLocked(ctx, chID, lock)
		if lock {
			respondEphemeral(s, i, "🔒 Channel locked. Use `/vc permit` or accept join requests to let people in.")
		} else {
			respondEphemeral(s, i, "🔓 Channel unlocked.")
		}

	case "permit":
		target := opts["member"].UserValue(s)
		if err := h.updateOverwrite(s, chID, target.ID, discordgo.PermissionOverwriteTypeMember, tempVCMemberAllow, 0, discordgo.PermissionVoiceConnect); err != nil {
			respondEphemeral(s, i, "❌ Could not update channel permissions.")
			return
		}
		respondEphemeral(s, i, fmt.Sprintf("✅ <@%s> can join this channel.", target.ID))

	case "deny", "kick":
		target := opts["member"].UserValue(s)
		if target.ID == tc.OwnerID && !isAdmin {
			respondEphemeral(s, i, "❌ You can't do that to the Channel Owner.")
			return
		}
		if h.hasAdmin(s, i.GuildID, chID, target.ID) {
			respondEphemeral(s, i, "❌ Server Owners keep access to every channel.")
			return
		}
		if sub.Name == "deny" {
			if err := h.updateOverwrite(s, chID, target.ID, discordgo.PermissionOverwriteTypeMember, 0, discordgo.PermissionVoiceConnect, discordgo.PermissionVoiceConnect); err != nil {
				respondEphemeral(s, i, "❌ Could not update channel permissions.")
				return
			}
		}
		h.removeFromChannel(s, i.GuildID, chID, target.ID)
		if sub.Name == "deny" {
			respondEphemeral(s, i, fmt.Sprintf("🚫 <@%s> can no longer join this channel.", target.ID))
		} else {
			respondEphemeral(s, i, fmt.Sprintf("👢 <@%s> was removed from this channel.", target.ID))
		}

	case "transfer":
		target := opts["member"].UserValue(s)
		if target.Bot || target.ID == tc.OwnerID {
			respondEphemeral(s, i, "❌ Choose a different, non-bot member.")
			return
		}
		if !isAdmin && !h.isInChannel(s, i.GuildID, chID, target.ID) {
			respondEphemeral(s, i, "❌ The new owner must be in the channel.")
			return
		}
		if !h.canOwn(s, i.GuildID, chID, target.ID) {
			respondEphemeral(s, i, "❌ That member can't own a temporary voice channel (Level 2+ required).")
			return
		}
		h.assignOwner(ctx, s, tc, target.ID)
		respondEphemeral(s, i, fmt.Sprintf("👑 <@%s> is now the Channel Owner.", target.ID))

	case "delete":
		if !isAdmin {
			respondEphemeral(s, i, "❌ Only Server Owners can delete a temporary voice channel.")
			return
		}
		h.destroy(ctx, s, chID)
		respondEphemeral(s, i, "🗑️ Temporary voice channel deleted.")

	default:
		respondEphemeral(s, i, "Unknown subcommand.")
	}
}

func (h *TempVoiceHandler) handleClaim(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate) {
	callerID := i.Member.User.ID
	vs, err := s.State.VoiceState(i.GuildID, callerID)
	if err != nil || vs.ChannelID == "" {
		respondEphemeral(s, i, "❌ Join the temporary voice channel you want to claim first.")
		return
	}
	tc, ok := h.svc.Get(vs.ChannelID)
	if !ok {
		respondEphemeral(s, i, "❌ This is not a temporary voice channel.")
		return
	}
	if tc.OwnerID == callerID {
		respondEphemeral(s, i, "You already own this channel.")
		return
	}
	if h.isInChannel(s, i.GuildID, tc.ChannelID, tc.OwnerID) {
		respondEphemeral(s, i, "❌ The Channel Owner is still here.")
		return
	}
	if !h.canOwn(s, i.GuildID, tc.ChannelID, callerID) {
		respondEphemeral(s, i, "❌ You need Level 2+ (and no voice restriction) to own a temporary voice channel.")
		return
	}
	h.assignOwner(ctx, s, tc, callerID)
	respondEphemeral(s, i, "👑 You are now the Channel Owner.")
}

// resolveTarget finds the temp channel a command acts on and enforces owner / Server Owner access.
func (h *TempVoiceHandler) resolveTarget(s *discordgo.Session, i *discordgo.InteractionCreate, opts map[string]*discordgo.ApplicationCommandInteractionDataOption, isAdmin bool) (*domain.TempVoiceChannel, bool) {
	callerID := i.Member.User.ID
	var channelID string

	if opt, ok := opts["channel"]; ok {
		if !isAdmin {
			respondEphemeral(s, i, "❌ Only Server Owners can target another channel.")
			return nil, false
		}
		channelID = opt.ChannelValue(s).ID
	} else {
		vs, err := s.State.VoiceState(i.GuildID, callerID)
		if err != nil || vs.ChannelID == "" {
			respondEphemeral(s, i, "❌ Join your temporary voice channel first.")
			return nil, false
		}
		channelID = vs.ChannelID
	}

	tc, ok := h.svc.Get(channelID)
	if !ok {
		respondEphemeral(s, i, "❌ That is not a temporary voice channel.")
		return nil, false
	}
	if isAdmin {
		return tc, true
	}
	if h.svc.IsBanned(callerID) {
		respondEphemeral(s, i, "❌ Your ability to manage temporary voice channels has been removed.")
		return nil, false
	}
	if tc.OwnerID != callerID {
		respondEphemeral(s, i, fmt.Sprintf("❌ Only the Channel Owner (<@%s>) can do that.", tc.OwnerID))
		return nil, false
	}
	return tc, true
}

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
		respondEphemeral(s, i, "❌ This voice channel no longer exists.")
		return
	}
	userID := i.Member.User.ID
	if !tc.Locked {
		respondEphemeral(s, i, "This channel is unlocked, so you can simply join it.")
		return
	}
	if userID == tc.OwnerID {
		respondEphemeral(s, i, "You own this channel.")
		return
	}

	key := channelID + ":" + userID
	h.reqMu.Lock()
	if last, seen := h.requests[key]; seen && time.Since(last) < tempVCRequestCooldwn {
		h.reqMu.Unlock()
		respondEphemeral(s, i, "⏱️ You already asked recently. Please wait a moment.")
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
		respondEphemeral(s, i, "❌ Could not send your request.")
		return
	}
	respondEphemeral(s, i, "📨 Request sent to the Channel Owner.")
}

func (h *TempVoiceHandler) handleDecision(s *discordgo.Session, i *discordgo.InteractionCreate, channelID, userID string, accept bool) {
	tc, ok := h.svc.Get(channelID)
	if !ok {
		respondEphemeral(s, i, "❌ This voice channel no longer exists.")
		return
	}
	callerID := i.Member.User.ID
	isAdmin := i.Member.Permissions&discordgo.PermissionAdministrator != 0
	if !isAdmin && (callerID != tc.OwnerID || h.svc.IsBanned(callerID)) {
		respondEphemeral(s, i, "❌ Only the Channel Owner can answer join requests.")
		return
	}

	text := fmt.Sprintf("❌ <@%s>'s request was declined by <@%s>.", userID, callerID)
	if accept {
		if err := h.updateOverwrite(s, channelID, userID, discordgo.PermissionOverwriteTypeMember, tempVCMemberAllow, 0, discordgo.PermissionVoiceConnect); err != nil {
			respondEphemeral(s, i, "❌ Could not grant access.")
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
