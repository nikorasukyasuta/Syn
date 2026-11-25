package id_verify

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
	"syn/internal/discord/handlers/verify"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
)

// IDVerifyHandler manages the dedicated 18+ ID verification flow:
//   - User-initiated ID verification panel button ("btn_id_verify_start")
//   - Staff-gated slash commands (/id-verify panel, approve, deny, revoke, status)
//   - Staff-gated review buttons ("btn_id_verify_approve:<uid>", "btn_id_verify_deny:<uid>")
type IDVerifyHandler struct {
	svc           *service.IDVerificationService
	pointsSvc     *service.PointsService
	verifyHandler *verify.VerifyHandler
	cfg           *config.Config
	cache         *cache.ResourceCache
	lockMgr       *syncutil.UserLockManager
	logger        *slog.Logger
}

// SetPointsService attaches the PointsService so that approving or revoking 18+ ID verification
// immediately synchronizes the member's Level 2+ Discord roles.
func (h *IDVerifyHandler) SetPointsService(svc *service.PointsService) {
	h.pointsSvc = svc
}

// SetVerifyHandler attaches the VerifyHandler so that pressing the Approve button in an
// 18+ ID verification ticket runs the exact /verify-member workflow (role transition,
// level role sync, and #general welcome message).
func (h *IDVerifyHandler) SetVerifyHandler(vh *verify.VerifyHandler) {
	h.verifyHandler = vh
}

func (h *IDVerifyHandler) syncMemberPointsRoles(ctx context.Context, s *discordgo.Session, guildID, userID string) {
	if h.pointsSvc == nil || guildID == "" || userID == "" {
		return
	}
	h.pointsSvc.SetDiscord(s)
	highest := domain.LevelCurious
	if mp, err := h.pointsSvc.GetMemberPoints(ctx, guildID, userID); err == nil && mp != nil && mp.HighestLevel > highest {
		highest = mp.HighestLevel
	}
	h.pointsSvc.SyncMemberLevelRoles(guildID, userID, highest)
}

// NewIDVerifyHandler constructs a new IDVerifyHandler and ensures all configured
// Server Staff, Server Helper, and ID Reviewer/Checker roles are registered on the service.
func NewIDVerifyHandler(
	svc *service.IDVerificationService,
	cfg *config.Config,
	resCache *cache.ResourceCache,
	lockMgr *syncutil.UserLockManager,
	logger *slog.Logger,
) *IDVerifyHandler {
	if logger == nil {
		logger = slog.Default()
	}
	if svc != nil && cfg != nil {
		svc.AddAllowedRoles(cfg.IDVerifyReviewerRoleIDs()...)
	}
	return &IDVerifyHandler{
		svc:     svc,
		cfg:     cfg,
		cache:   resCache,
		lockMgr: lockMgr,
		logger:  logger,
	}
}

// IDVerifyCommandDefinition returns the Discord slash command schema for /id-verify
// (restricted to 18+ ID verification ticket channels and accessible to Server Staff, Server Helpers, and ID Reviewers).
func IDVerifyCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "id-verify",
		Description:  "18+ ID Verification ticket review suite (only works inside #id-verify-* ticket channels)",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "panel",
				Description: "Post the interactive 18+ ID Verification Panel (Staff/Reviewers)",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "approve",
				Description: "Approve this ticket's 18+ ID verification and grant Verified & ID Verified roles",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Member to approve (defaults to the current id-verify ticket applicant)",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
					{
						Name:        "notes",
						Description: "Optional verification review notes",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "deny",
				Description: "Deny this ticket's 18+ ID verification request and close the channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "reason",
						Description: "Reason for denying the ID verification",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "member",
						Description: "Member to deny (defaults to the current id-verify ticket applicant)",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
				},
			},
			{
				Name:        "revoke",
				Description: "Revoke a member's 18+ verification status and restore Unverified role",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Member whose 18+ verification should be revoked (defaults to ticket applicant)",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
					{
						Name:        "reason",
						Description: "Reason for revoking 18+ verification",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "status",
				Description: "Inspect a member's 18+ verification status and active ID requests",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Member to inspect (defaults to the current id-verify ticket applicant)",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
				},
			},
		},
	}
}

// HandleIDVerifyCommand routes incoming /id-verify subcommands (Server Staff, Helpers & ID Reviewers)
// and enforces that the command is executed exclusively inside an 18+ ID verification ticket channel.
func (h *IDVerifyHandler) HandleIDVerifyCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || !h.isAuthorizedReviewer(s, i.GuildID, i.Member.Roles) {
		h.respondEphemeral(s, i, "❌ Insufficient permissions: `/id-verify` commands are restricted to Server Staff, Server Helpers, and ID Reviewers.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	isTicketChan, activeReq := h.isIDVerificationTicketChannel(ctx, s, guildID, i.ChannelID)
	if !isTicketChan {
		h.respondEphemeral(s, i, "❌ `/id-verify` can only be used inside an 18+ ID verification ticket channel (`#id-verify-*`).")
		return
	}

	options := i.ApplicationCommandData().Options
	if len(options) == 0 {
		h.respondEphemeral(s, i, "Please specify a subcommand: `/id-verify approve`, `deny`, `revoke`, `status`, or `panel`.")
		return
	}

	subCmd := options[0]
	switch subCmd.Name {
	case "panel":
		h.handleCommandPanel(s, i)
	case "approve":
		h.handleCommandApprove(s, i, subCmd.Options)
	case "deny":
		h.handleCommandDeny(s, i, subCmd.Options)
	case "revoke":
		h.handleCommandRevoke(s, i, subCmd.Options, activeReq)
	case "status":
		h.handleCommandStatus(s, i, subCmd.Options, activeReq)
	default:
		h.respondEphemeral(s, i, "Unknown `/id-verify` subcommand.")
	}
}

func (h *IDVerifyHandler) handleCommandPanel(s *discordgo.Session, i *discordgo.InteractionCreate) {
	embed := BuildIDVerifyPanelEmbed()
	components := BuildIDVerifyPanelButtons()

	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds:     []*discordgo.MessageEmbed{embed},
			Components: components,
		},
	}); err != nil {
		h.logger.Error("failed to post ID verification panel", "error", err)
	}
}

func (h *IDVerifyHandler) handleCommandApprove(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	var targetUserID string
	var notes string

	for _, opt := range opts {
		switch opt.Name {
		case "member":
			targetUserID = extractOptionUserID(s, opt)
		case "notes":
			notes = opt.StringValue()
		}
	}

	h.executeApprove(s, i, targetUserID, i.ChannelID, notes, false)
}

func (h *IDVerifyHandler) handleCommandDeny(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	var targetUserID string
	var reason string

	for _, opt := range opts {
		switch opt.Name {
		case "member":
			targetUserID = extractOptionUserID(s, opt)
		case "reason":
			reason = opt.StringValue()
		}
	}

	h.executeDeny(s, i, targetUserID, i.ChannelID, reason, false)
}

func (h *IDVerifyHandler) handleCommandRevoke(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
	activeReq *domain.IDVerificationRequest,
) {
	var targetUserID string
	var reason string

	for _, opt := range opts {
		switch opt.Name {
		case "member":
			targetUserID = extractOptionUserID(s, opt)
		case "reason":
			reason = opt.StringValue()
		}
	}

	if targetUserID == "" && activeReq != nil {
		targetUserID = activeReq.UserID
	}

	h.executeRevoke(s, i, targetUserID, reason)
}

func (h *IDVerifyHandler) executeRevoke(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	targetUserID, reason string,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	if targetUserID == "" && i.ChannelID != "" {
		if req, err := h.svc.GetRequestByChannel(ctx, guildID, i.ChannelID); err == nil && req != nil {
			targetUserID = req.UserID
		}
	}

	if targetUserID == "" {
		h.respondEphemeral(s, i, "❌ Please specify a valid `member` to revoke.")
		return
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(targetUserID)
		defer unlock()
	}

	_, err := h.svc.Revoke(ctx, guildID, i.Member.User.ID, i.Member.Roles, targetUserID, reason)
	if err != nil {
		if errors.Is(err, domain.ErrNotVerified) {
			h.respondEphemeral(s, i, fmt.Sprintf("⚠️ <@%s> is not currently marked as 18+ verified.", targetUserID))
			return
		}
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Failed to revoke verification: %v", err))
		return
	}

	// Remove 18+ ID Verified role in Discord
	idRoleID := h.idVerifiedRoleID()
	if idRoleID != "" {
		_ = s.GuildMemberRoleRemove(guildID, targetUserID, idRoleID)
	}

	// Sync community level roles (removes Level 2+ Discord roles until member is 18+ ID verified again)
	h.syncMemberPointsRoles(ctx, s, guildID, targetUserID)
	// Restore Unverified role only if the member does not hold the standard Verified role
	if h.cfg.UnverifiedRoleID != "" {
		hasStandardVerified := false
		if h.cfg.VerifiedRoleID != "" && h.cfg.VerifiedRoleID != idRoleID {
			if targetMember, mErr := s.GuildMember(guildID, targetUserID); mErr == nil && targetMember != nil {
				hasStandardVerified = hasRoleID(targetMember.Roles, h.cfg.VerifiedRoleID)
			}
		}
		if !hasStandardVerified {
			_ = s.GuildMemberRoleAdd(guildID, targetUserID, h.cfg.UnverifiedRoleID)
		}
	}

	h.logIDVerifyEvent(s, guildID, "🚫 18+ Verification Revoked", 0xE74C3C, targetUserID, i.Member.User.ID, reason)
	h.respondEphemeral(s, i, fmt.Sprintf("✅ Revoked 18+ ID verification for <@%s> and removed their ID Verified role.", targetUserID))
}

func (h *IDVerifyHandler) handleCommandStatus(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
	activeReq *domain.IDVerificationRequest,
) {
	var targetUserID string
	for _, opt := range opts {
		if opt.Name == "member" {
			targetUserID = extractOptionUserID(s, opt)
		}
	}

	if targetUserID == "" && activeReq != nil {
		targetUserID = activeReq.UserID
	}

	h.executeStatus(s, i, targetUserID)
}

func (h *IDVerifyHandler) executeStatus(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	targetUserID string,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	if targetUserID == "" && i.ChannelID != "" {
		if req, err := h.svc.GetRequestByChannel(ctx, guildID, i.ChannelID); err == nil && req != nil {
			targetUserID = req.UserID
		}
	}

	if targetUserID == "" {
		h.respondEphemeral(s, i, "❌ Please specify a `member` to inspect.")
		return
	}

	ver, pendingReq, err := h.svc.GetStatus(ctx, guildID, i.Member.User.ID, i.Member.Roles, targetUserID)
	if err != nil {
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Failed to query verification status: %v", err))
		return
	}

	statusStr := "🔴 Unverified"
	verifiedByStr := "N/A"
	verifiedAtStr := "N/A"
	color := 0xF59E0B

	if ver != nil && ver.IsVerified {
		statusStr = "🟢 18+ Verified"
		verifiedByStr = fmt.Sprintf("<@%s>", ver.VerifiedByID)
		verifiedAtStr = fmt.Sprintf("<t:%d:F>", ver.VerifiedAt.Unix())
		color = 0x2ECC71
	}

	pendingStr := "None"
	if pendingReq != nil {
		pendingStr = fmt.Sprintf("🟡 Pending in <#%s> (opened <t:%d:R>)", pendingReq.ChannelID, pendingReq.CreatedAt.Unix())
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🪪 18+ ID Verification Status",
		Description: fmt.Sprintf("Verification record for <@%s> (`%s`):", targetUserID, targetUserID),
		Color:       color,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Verification Status",
				Value:  statusStr,
				Inline: true,
			},
			{
				Name:   "Verified By",
				Value:  verifiedByStr,
				Inline: true,
			},
			{
				Name:   "Timestamp",
				Value:  verifiedAtStr,
				Inline: true,
			},
			{
				Name:   "Active ID Session",
				Value:  pendingStr,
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

// HandleComponentInteraction processes button clicks for the ID verification system:
//   - "btn_id_verify_start" (User-initiated button on panel)
//   - "btn_id_verify_approve:<userID>" (Staff-only button inside verification channel)
//   - "btn_id_verify_deny:<userID>" (Staff-only button inside verification channel)
func (h *IDVerifyHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	customID := i.MessageComponentData().CustomID

	if customID == "btn_id_verify_start" {
		h.processStartVerification(s, i)
		return true
	}

	if strings.HasPrefix(customID, "btn_id_verify_approve:") {
		if i.Member == nil || !h.isAuthorizedReviewer(s, i.GuildID, i.Member.Roles) {
			h.respondEphemeral(s, i, "❌ Insufficient permissions: Only Server Staff, Server Helpers, and ID Reviewers can approve ID verifications.")
			return true
		}
		targetUserID := strings.TrimPrefix(customID, "btn_id_verify_approve:")
		h.executeApprove(s, i, targetUserID, i.ChannelID, "Approved via ID verification review panel", true)
		return true
	}

	if strings.HasPrefix(customID, "btn_id_verify_deny:") {
		if i.Member == nil || !h.isAuthorizedReviewer(s, i.GuildID, i.Member.Roles) {
			h.respondEphemeral(s, i, "❌ Insufficient permissions: Only Server Staff, Server Helpers, and ID Reviewers can deny ID verifications.")
			return true
		}
		targetUserID := strings.TrimPrefix(customID, "btn_id_verify_deny:")
		h.promptDenyModal(s, i, targetUserID)
		return true
	}

	if strings.HasPrefix(customID, "btn_id_verify_status:") {
		if i.Member == nil || !h.isAuthorizedReviewer(s, i.GuildID, i.Member.Roles) {
			h.respondEphemeral(s, i, "❌ Insufficient permissions: Only Server Staff, Server Helpers, and ID Reviewers can inspect ID verification status.")
			return true
		}
		targetUserID := strings.TrimPrefix(customID, "btn_id_verify_status:")
		h.executeStatus(s, i, targetUserID)
		return true
	}

	if strings.HasPrefix(customID, "btn_id_verify_revoke:") {
		if i.Member == nil || !h.isAuthorizedReviewer(s, i.GuildID, i.Member.Roles) {
			h.respondEphemeral(s, i, "❌ Insufficient permissions: Only Server Staff, Server Helpers, and ID Reviewers can revoke ID verifications.")
			return true
		}
		targetUserID := strings.TrimPrefix(customID, "btn_id_verify_revoke:")
		h.executeRevoke(s, i, targetUserID, "Revoked via ID verification review panel")
		return true
	}

	return false
}

// HandleModalSubmit processes staff denial modal submissions ("modal_id_verify_deny:<userID>").
func (h *IDVerifyHandler) HandleModalSubmit(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.ModalSubmitData()
	if !strings.HasPrefix(data.CustomID, "modal_id_verify_deny:") {
		return false
	}

	if i.Member == nil || !h.isAuthorizedReviewer(s, i.GuildID, i.Member.Roles) {
		h.respondEphemeral(s, i, "❌ Insufficient permissions: Only Server Staff, Server Helpers, and ID Reviewers can deny ID verifications.")
		return true
	}

	targetUserID := strings.TrimPrefix(data.CustomID, "modal_id_verify_deny:")
	inputs := common.ExtractModalInputs(data.Components)
	reason := strings.TrimSpace(inputs["deny_reason"])
	if reason == "" {
		reason = "ID verification requirements were not met"
	}

	h.executeDeny(s, i, targetUserID, i.ChannelID, reason, true)
	return true
}

func (h *IDVerifyHandler) respondEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, message string) {
	common.RespondEphemeral(s, i, message)
}

func (h *IDVerifyHandler) sendDeferredFollowup(s *discordgo.Session, i *discordgo.InteractionCreate, message string) {
	_, _ = s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
		Content: message,
		Flags:   discordgo.MessageFlagsEphemeral,
	})
}

func extractOptionUserID(s *discordgo.Session, opt *discordgo.ApplicationCommandInteractionDataOption) string {
	if opt == nil {
		return ""
	}
	if strVal, ok := opt.Value.(string); ok && strVal != "" {
		return strVal
	}
	if u := opt.UserValue(s); u != nil {
		return u.ID
	}
	return ""
}

// idVerifiedRoleID returns the dedicated IDVerifiedRoleID if configured,
// falling back to VerifiedRoleID if IDVerifiedRoleID is omitted.
func (h *IDVerifyHandler) idVerifiedRoleID() string {
	if h.cfg != nil && h.cfg.IDVerifiedRoleID != "" {
		return h.cfg.IDVerifiedRoleID
	}
	if h.cfg != nil {
		return h.cfg.VerifiedRoleID
	}
	return ""
}

func hasRoleID(roles []string, target string) bool {
	if target == "" {
		return false
	}
	for _, r := range roles {
		if r == target {
			return true
		}
	}
	return false
}
