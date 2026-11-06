package honeypot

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
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
)

// HoneypotReleaseButtonPrefix is the custom ID prefix for the interactive staff release button.
const HoneypotReleaseButtonPrefix = "btn_honeypot_release:"

// HoneypotChannelTopic is the blatant warning topic set on the honeypot channel.
const HoneypotChannelTopic = "⛔ AUTOMATED BOT SPAM TRAP — DO NOT TYPE IN THIS CHANNEL! Typing anything here immediately quarantines your account with the Spammer role and automatically kicks you after 3 days."

// HoneypotCommandDefinition returns the slash command specification for /honeypot (Staff Only).
func HoneypotCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:                     "honeypot",
		Description:              "[Staff Only] Manage the Honeypot spam-trap channel and Spammer quarantines",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "release",
				Description: "Remove a user from Spammer quarantine, restore their roles, and cancel the 3-day auto-kick",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "user",
						Description: "The quarantined member to release",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
				},
			},
			{
				Name:        "setup",
				Description: "Provision or re-sync the Honeypot spam-trap channel, Spammer role, and blatant warning notice",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Existing channel to use as the Honeypot (omit to auto-create #⛔-do-not-type-here)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
						},
						Required: false,
					},
				},
			},
			{
				Name:        "list",
				Description: "List all users currently in Spammer quarantine and their 3-day auto-kick deadlines",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "status",
				Description: "View Honeypot channel configuration, Spammer role, and active quarantine summary",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
		},
	}
}

// UnquarantineCommandDefinition returns the standalone /unquarantine slash command for Staff convenience.
func UnquarantineCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:                     "unquarantine",
		Description:              "[Staff Only] Remove a user from Honeypot Spammer quarantine and restore their roles",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "user",
				Description: "The quarantined member to release from Spammer quarantine",
				Type:        discordgo.ApplicationCommandOptionUser,
				Required:    true,
			},
		},
	}
}

// HoneypotHandler coordinates Discord events, message deletions, and staff moderation commands
// for the Honeypot Spam-Trap channel.
type HoneypotHandler struct {
	svc     *service.HoneypotService
	cfg     *config.Config
	cache   *cache.ResourceCache
	lockMgr *syncutil.UserLockManager
	logger  *slog.Logger
	session *discordgo.Session
}

// NewHoneypotHandler constructs a new HoneypotHandler.
func NewHoneypotHandler(
	svc *service.HoneypotService,
	cfg *config.Config,
	resCache *cache.ResourceCache,
	lockMgr *syncutil.UserLockManager,
	logger *slog.Logger,
) *HoneypotHandler {
	if logger == nil {
		logger = slog.Default()
	}
	h := &HoneypotHandler{
		svc:     svc,
		cfg:     cfg,
		cache:   resCache,
		lockMgr: lockMgr,
		logger:  logger,
	}

	if svc != nil {
		svc.SetOutcomeHook(h.handleQuarantineOutcome)
	}

	return h
}

// AttachSession binds the live Discord session for posting staff alert embeds.
func (h *HoneypotHandler) AttachSession(s *discordgo.Session) {
	h.session = s
}

// HandleHoneypotCommand routes /honeypot slash subcommands.
func (h *HoneypotHandler) HandleHoneypotCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	data := i.ApplicationCommandData()
	if len(data.Options) == 0 {
		common.RespondEphemeral(s, i, "Invalid command usage: subcommand required.")
		return
	}

	sub := data.Options[0]
	switch sub.Name {
	case "release":
		if len(sub.Options) == 0 {
			common.RespondEphemeral(s, i, "Specify the user to release from quarantine.")
			return
		}
		target := common.ResolveTargetUser(s, data, sub.Options[0])
		h.executeRelease(s, i, target)

	case "setup":
		channelID := ""
		if len(sub.Options) > 0 {
			if ch := common.ResolveTargetChannel(s, data, sub.Options[0]); ch != nil {
				channelID = ch.ID
			}
		}
		h.handleSetup(s, i, channelID)

	case "list":
		h.handleList(s, i)

	case "status":
		h.handleStatus(s, i)

	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown subcommand: `%s`", sub.Name))
	}
}

// HandleUnquarantineCommand handles the standalone /unquarantine slash command.
func (h *HoneypotHandler) HandleUnquarantineCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	data := i.ApplicationCommandData()
	if len(data.Options) == 0 {
		common.RespondEphemeral(s, i, "Specify the user to release from Spammer quarantine.")
		return
	}
	target := common.ResolveTargetUser(s, data, data.Options[0])
	h.executeRelease(s, i, target)
}

func (h *HoneypotHandler) executeRelease(s *discordgo.Session, i *discordgo.InteractionCreate, targetUser *discordgo.User) {
	if targetUser == nil {
		common.RespondEphemeral(s, i, "❌ Could not resolve the target member.")
		return
	}

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	actorID := ""
	if i.Member != nil && i.Member.User != nil {
		actorID = i.Member.User.ID
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(targetUser.ID)
		defer unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	q, err := h.svc.Release(ctx, guildID, targetUser.ID, actorID)
	if errors.Is(err, domain.ErrNotQuarantined) {
		common.RespondEphemeral(s, i, fmt.Sprintf("ℹ️ <@%s> is not currently in active Honeypot quarantine (any stray `Spammer` role was removed if present).", targetUser.ID))
		return
	}

	restoredCount := 0
	if q != nil {
		restoredCount = len(q.RemovedRoleIDs)
	}

	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("⚠️ Released <@%s> from Spammer quarantine and cancelled their 3-day auto-kick timer, but some roles could not be restored automatically: `%v`", targetUser.ID, err))
		h.logger.Warn("honeypot: partial role restoration on release", "user_id", targetUser.ID, "error", err)
	} else {
		common.RespondEphemeral(s, i, fmt.Sprintf("✅ Successfully released <@%s> (`%s`) from Spammer quarantine.\nRestored `%d` saved role(s) and cancelled the 3-day auto-kick timer.", targetUser.ID, targetUser.Username, restoredCount))
	}

	h.sendStaffReleaseNotice(s, q, targetUser.ID, actorID)
}

func (h *HoneypotHandler) handleSetup(s *discordgo.Session, i *discordgo.InteractionCreate, explicitChannelID string) {
	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	chID, roleID, warnMsgID, err := h.EnsureHoneypot(ctx, s, guildID, explicitChannelID)
	if err != nil {
		h.logger.Error("honeypot: setup failed", "guild_id", guildID, "error", err)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to configure Honeypot spam trap: `%v`", err))
		return
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🍯 Honeypot Spam-Trap Active & Configured",
		Description: "The Honeypot spam-trap channel and Spammer role are fully provisioned and synchronized.",
		Color:       0x57F287,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Trap Channel",
				Value:  fmt.Sprintf("<#%s> (`%s`)", chID, chID),
				Inline: true,
			},
			{
				Name:   "Spammer Role",
				Value:  fmt.Sprintf("<@&%s> (`%s`)", roleID, roleID),
				Inline: true,
			},
			{
				Name:   "Auto-Kick Timer",
				Value:  fmt.Sprintf("`%s` (3 Days)", h.svc.KickDelay().String()),
				Inline: true,
			},
			{
				Name:   "Pinned Warning Message",
				Value:  fmt.Sprintf("Message ID: `%s`", warnMsgID),
				Inline: false,
			},
			{
				Name: "Security Notice",
				Value: "• Non-staff users who send any message here will be immediately quarantined with the Spammer role and stripped of all other roles.\n" +
					"• If not released by Staff within 3 days, they will be automatically kicked.\n" +
					"• Staff members holding configured staff roles are exempt and will only have their message deleted.",
				Inline: false,
			},
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{embed},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

func (h *HoneypotHandler) handleList(s *discordgo.Session, i *discordgo.InteractionCreate) {
	list := h.svc.ActiveQuarantines()
	if len(list) == 0 {
		common.RespondEphemeral(s, i, "✅ No members are currently in Honeypot Spammer quarantine.")
		return
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("**%d Quarantined Member(s):**\n\n", len(list)))

	now := time.Now().UTC()
	for idx, q := range list {
		timeLeft := q.KickAt.Sub(now)
		var timeStr string
		if timeLeft <= 0 {
			timeStr = "**Due for auto-kick now**"
		} else {
			hours := int(timeLeft.Hours())
			mins := int(timeLeft.Minutes()) % 60
			timeStr = fmt.Sprintf("%dh %dm remaining", hours, mins)
		}

		sb.WriteString(fmt.Sprintf(
			"**%d.** <@%s> (`%s`) — Kick: <t:%d:R> (%s) • Saved roles: `%d`\n",
			idx+1,
			q.UserID,
			q.Username,
			q.KickAt.Unix(),
			timeStr,
			len(q.RemovedRoleIDs),
		))
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🍯 Honeypot Spammer Quarantines",
		Description: sb.String(),
		Color:       0xED4245,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Use /unquarantine user:<@user> or the alert button to release",
		},
		Timestamp: now.Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{embed},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

func (h *HoneypotHandler) handleStatus(s *discordgo.Session, i *discordgo.InteractionCreate) {
	hpCfg := h.svc.Config()
	activeCount := len(h.svc.ActiveQuarantines())

	chDisplay := "*Not configured (run `/honeypot setup`)*"
	if hpCfg.ChannelID != "" {
		chDisplay = fmt.Sprintf("<#%s> (`%s`)", hpCfg.ChannelID, hpCfg.ChannelID)
	}

	roleDisplay := "*Not configured*"
	if hpCfg.SpammerRoleID != "" {
		roleDisplay = fmt.Sprintf("<@&%s> (`%s`)", hpCfg.SpammerRoleID, hpCfg.SpammerRoleID)
	}

	msgDisplay := "*None*"
	if hpCfg.WarningMessageID != "" {
		msgDisplay = fmt.Sprintf("`%s`", hpCfg.WarningMessageID)
	}

	embed := &discordgo.MessageEmbed{
		Title: "🍯 Honeypot Configuration & Status",
		Color: 0x5865F2,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Honeypot Channel",
				Value:  chDisplay,
				Inline: true,
			},
			{
				Name:   "Spammer Role",
				Value:  roleDisplay,
				Inline: true,
			},
			{
				Name:   "Active Quarantines",
				Value:  fmt.Sprintf("`%d` member(s)", activeCount),
				Inline: true,
			},
			{
				Name:   "Auto-Kick Delay",
				Value:  fmt.Sprintf("`%s`", h.svc.KickDelay().String()),
				Inline: true,
			},
			{
				Name:   "Warning Message",
				Value:  msgDisplay,
				Inline: true,
			},
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{embed},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

// HandleComponentInteraction processes the interactive release button in staff alert channels.
func (h *HoneypotHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	compData := i.MessageComponentData()
	if !strings.HasPrefix(compData.CustomID, HoneypotReleaseButtonPrefix) {
		return false
	}

	targetUserID := strings.TrimPrefix(compData.CustomID, HoneypotReleaseButtonPrefix)
	if targetUserID == "" {
		return false
	}

	// Verify the clicking user has Staff or Administrator permissions
	if !h.isStaffMember(i.Member) {
		common.RespondEphemeral(s, i, "⛔ You do not have permission to release quarantined members.")
		return true
	}

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	actorID := ""
	if i.Member != nil && i.Member.User != nil {
		actorID = i.Member.User.ID
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(targetUserID)
		defer unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	q, err := h.svc.Release(ctx, guildID, targetUserID, actorID)
	if errors.Is(err, domain.ErrNotQuarantined) {
		common.RespondEphemeral(s, i, fmt.Sprintf("ℹ️ <@%s> is already released from quarantine.", targetUserID))
		return true
	}

	restoredCount := 0
	if q != nil {
		restoredCount = len(q.RemovedRoleIDs)
	}

	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("⚠️ Released <@%s> and cancelled auto-kick, but some roles could not be restored: `%v`", targetUserID, err))
	} else {
		common.RespondEphemeral(s, i, fmt.Sprintf("✅ Released <@%s> from Spammer quarantine and restored `%d` role(s).", targetUserID, restoredCount))
	}

	h.sendStaffReleaseNotice(s, q, targetUserID, actorID)

	// Update original staff alert button in-place to show released state
	if i.Message != nil {
		disabledRow := discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: HoneypotReleaseButtonPrefix + targetUserID,
					Label:    fmt.Sprintf("Released by %s", i.Member.User.Username),
					Style:    discordgo.SecondaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "✅"},
					Disabled: true,
				},
			},
		}
		_, _ = s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID:         i.Message.ID,
			Channel:    i.Message.ChannelID,
			Components: &[]discordgo.MessageComponent{disabledRow},
		})
	}

	return true
}

func (h *HoneypotHandler) isStaffMember(member *discordgo.Member) bool {
	if member == nil || h.cfg == nil {
		return false
	}
	if member.Permissions&discordgo.PermissionAdministrator != 0 {
		return true
	}
	staffRoles := h.cfg.TicketStaffRoleIDs()
	staffSet := make(map[string]struct{}, len(staffRoles))
	for _, r := range staffRoles {
		staffSet[r] = struct{}{}
	}
	for _, r := range member.Roles {
		if _, ok := staffSet[r]; ok {
			return true
		}
	}
	return false
}
