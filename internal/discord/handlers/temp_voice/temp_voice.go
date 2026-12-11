package temp_voice

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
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

// HandleTempVoiceCommand routes /vc subcommands.
func (h *TempVoiceHandler) HandleTempVoiceCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || i.Member.User == nil {
		return
	}
	data := i.ApplicationCommandData()
	if len(data.Options) == 0 {
		common.RespondEphemeral(s, i, "Use one of the `/vc` subcommands.")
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
			common.RespondEphemeral(s, i, "❌ Only Server Owners can do that.")
			return
		}
		target := opts["member"].UserValue(s)
		if sub.Name == "ban" {
			if err := h.svc.Ban(ctx, i.GuildID, target.ID, callerID); err != nil {
				common.RespondEphemeral(s, i, "❌ Failed to update the restriction.")
				return
			}
			common.RespondEphemeral(s, i, fmt.Sprintf("🚫 <@%s> can no longer create or manage temporary voice channels.", target.ID))
		} else {
			if err := h.svc.Unban(ctx, i.GuildID, target.ID); err != nil {
				common.RespondEphemeral(s, i, "❌ Failed to update the restriction.")
				return
			}
			common.RespondEphemeral(s, i, fmt.Sprintf("✅ <@%s> can create temporary voice channels again.", target.ID))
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
			common.RespondEphemeral(s, i, "❌ Name must be between 1 and 100 characters.")
			return
		}
		if _, err := s.ChannelEditComplex(chID, &discordgo.ChannelEdit{Name: name}); err != nil {
			common.RespondEphemeral(s, i, "❌ Could not rename the channel (Discord limits renames to 2 per 10 minutes).")
			return
		}
		common.RespondEphemeral(s, i, fmt.Sprintf("✅ Renamed to **%s**.", name))

	case "limit":
		n := opts["count"].IntValue()
		if n < 0 || n > tempVCMaxLimit {
			common.RespondEphemeral(s, i, "❌ Limit must be between 0 and 99.")
			return
		}
		// ChannelEdit drops a zero limit (omitempty), so patch the field directly.
		_, err := s.RequestWithBucketID("PATCH", discordgo.EndpointChannel(chID), map[string]any{"user_limit": n}, discordgo.EndpointChannel(chID))
		if err != nil {
			common.RespondEphemeral(s, i, "❌ Could not change the user limit.")
			return
		}
		if n == 0 {
			common.RespondEphemeral(s, i, "✅ User limit removed.")
		} else {
			common.RespondEphemeral(s, i, fmt.Sprintf("✅ User limit set to **%d**.", n))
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
			common.RespondEphemeral(s, i, "❌ Could not update channel permissions.")
			return
		}
		_ = h.svc.SetLocked(ctx, chID, lock)
		if lock {
			common.RespondEphemeral(s, i, "🔒 Channel locked. Use `/vc permit` or accept join requests to let people in.")
		} else {
			common.RespondEphemeral(s, i, "🔓 Channel unlocked.")
		}

	case "permit":
		target := opts["member"].UserValue(s)
		if err := h.updateOverwrite(s, chID, target.ID, discordgo.PermissionOverwriteTypeMember, tempVCMemberAllow, 0, discordgo.PermissionVoiceConnect); err != nil {
			common.RespondEphemeral(s, i, "❌ Could not update channel permissions.")
			return
		}
		common.RespondEphemeral(s, i, fmt.Sprintf("✅ <@%s> can join this channel.", target.ID))

	case "deny", "kick":
		target := opts["member"].UserValue(s)
		if target.ID == tc.OwnerID && !isAdmin {
			common.RespondEphemeral(s, i, "❌ You can't do that to the Channel Owner.")
			return
		}
		if h.hasAdmin(s, i.GuildID, chID, target.ID) {
			common.RespondEphemeral(s, i, "❌ Server Owners keep access to every channel.")
			return
		}
		if sub.Name == "deny" {
			if err := h.updateOverwrite(s, chID, target.ID, discordgo.PermissionOverwriteTypeMember, 0, discordgo.PermissionVoiceConnect, discordgo.PermissionVoiceConnect); err != nil {
				common.RespondEphemeral(s, i, "❌ Could not update channel permissions.")
				return
			}
		}
		h.removeFromChannel(s, i.GuildID, chID, target.ID)
		if sub.Name == "deny" {
			common.RespondEphemeral(s, i, fmt.Sprintf("🚫 <@%s> can no longer join this channel.", target.ID))
		} else {
			common.RespondEphemeral(s, i, fmt.Sprintf("👢 <@%s> was removed from this channel.", target.ID))
		}

	case "transfer":
		target := opts["member"].UserValue(s)
		if target.Bot || target.ID == tc.OwnerID {
			common.RespondEphemeral(s, i, "❌ Choose a different, non-bot member.")
			return
		}
		if !isAdmin && !h.isInChannel(s, i.GuildID, chID, target.ID) {
			common.RespondEphemeral(s, i, "❌ The new owner must be in the channel.")
			return
		}
		if !h.canOwn(s, i.GuildID, chID, target.ID) {
			common.RespondEphemeral(s, i, "❌ That member can't own a temporary voice channel (**Level 4 — The Inner Circle** required).")
			return
		}
		h.assignOwner(ctx, s, tc, target.ID)
		common.RespondEphemeral(s, i, fmt.Sprintf("👑 <@%s> is now the Channel Owner.", target.ID))

	case "delete":
		if !isAdmin {
			common.RespondEphemeral(s, i, "❌ Only Server Owners can delete a temporary voice channel.")
			return
		}
		h.destroy(ctx, s, chID)
		common.RespondEphemeral(s, i, "🗑️ Temporary voice channel deleted.")

	default:
		common.RespondEphemeral(s, i, "Unknown subcommand.")
	}
}

func (h *TempVoiceHandler) handleClaim(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate) {
	callerID := i.Member.User.ID
	vs, err := s.State.VoiceState(i.GuildID, callerID)
	if err != nil || vs.ChannelID == "" {
		common.RespondEphemeral(s, i, "❌ Join the temporary voice channel you want to claim first.")
		return
	}
	tc, ok := h.svc.Get(vs.ChannelID)
	if !ok {
		common.RespondEphemeral(s, i, "❌ This is not a temporary voice channel.")
		return
	}
	if tc.OwnerID == callerID {
		common.RespondEphemeral(s, i, "You already own this channel.")
		return
	}
	if h.isInChannel(s, i.GuildID, tc.ChannelID, tc.OwnerID) {
		common.RespondEphemeral(s, i, "❌ The Channel Owner is still here.")
		return
	}
	if !h.canOwn(s, i.GuildID, tc.ChannelID, callerID) {
		common.RespondEphemeral(s, i, "❌ You need **👑 Level 4 — The Inner Circle** (and no voice restriction) to own a temporary voice channel.")
		return
	}
	h.assignOwner(ctx, s, tc, callerID)
	common.RespondEphemeral(s, i, "👑 You are now the Channel Owner.")
}

// resolveTarget finds the temp channel a command acts on and enforces owner / Server Owner access.
func (h *TempVoiceHandler) resolveTarget(s *discordgo.Session, i *discordgo.InteractionCreate, opts map[string]*discordgo.ApplicationCommandInteractionDataOption, isAdmin bool) (*domain.TempVoiceChannel, bool) {
	callerID := i.Member.User.ID
	var channelID string

	if opt, ok := opts["channel"]; ok {
		if !isAdmin {
			common.RespondEphemeral(s, i, "❌ Only Server Owners can target another channel.")
			return nil, false
		}
		channelID = opt.ChannelValue(s).ID
	} else {
		vs, err := s.State.VoiceState(i.GuildID, callerID)
		if err != nil || vs.ChannelID == "" {
			common.RespondEphemeral(s, i, "❌ Join your temporary voice channel first.")
			return nil, false
		}
		channelID = vs.ChannelID
	}

	tc, ok := h.svc.Get(channelID)
	if !ok {
		common.RespondEphemeral(s, i, "❌ That is not a temporary voice channel.")
		return nil, false
	}
	if isAdmin {
		return tc, true
	}
	if h.svc.IsBanned(callerID) {
		common.RespondEphemeral(s, i, "❌ Your ability to manage temporary voice channels has been removed.")
		return nil, false
	}
	if tc.OwnerID != callerID {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Only the Channel Owner (<@%s>) can do that.", tc.OwnerID))
		return nil, false
	}
	return tc, true
}
