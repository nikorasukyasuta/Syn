package points

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
	"syn/internal/service"
)

// PointsHandler handles /points, /points-staff, automatic daily check-in messages,
// guide channel provisioning, and interactive profile/leaderboard buttons.
type PointsHandler struct {
	svc              *service.PointsService
	cfg              *config.Config
	cache            *cache.ResourceCache
	logger           *slog.Logger
	onRolesRefreshed func(allLevelRoleIDs []string, level4RoleID string)
}

// NewPointsHandler constructs a new PointsHandler.
func NewPointsHandler(
	svc *service.PointsService,
	cfg *config.Config,
	resCache *cache.ResourceCache,
	logger *slog.Logger,
) *PointsHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &PointsHandler{
		svc:    svc,
		cfg:    cfg,
		cache:  resCache,
		logger: logger,
	}
}

// SetOnRolesRefreshed registers a callback invoked whenever Level 1–4 role IDs are resolved or created,
// allowing ReactionRoleService (protected roles) and TempVoiceService (Level 4 gate) to stay synchronized.
func (h *PointsHandler) SetOnRolesRefreshed(fn func(allLevelRoleIDs []string, level4RoleID string)) {
	h.onRolesRefreshed = fn
}

// HandleMessageCreate awards the automatic 5-point Daily Activity/Check-in on a member's first
// genuine message of at least 40 characters of the UTC day and ensures their unlocked community level roles are synced.
func (h *PointsHandler) HandleMessageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m == nil || m.Message == nil || m.Author == nil || m.Author.Bot || m.GuildID == "" {
		return
	}
	if h.cfg != nil && h.cfg.GuildID != "" && m.GuildID != h.cfg.GuildID {
		return
	}
	// Never award points in the Honeypot spam-trap channel
	if h.cfg != nil && h.cfg.HoneypotChannelID != "" && m.ChannelID == h.cfg.HoneypotChannelID {
		return
	}
	// Require a message with at least 40 characters (excluding leading/trailing whitespace)
	if utf8.RuneCountInString(strings.TrimSpace(m.Content)) < domain.DailyCheckinMinChars {
		return
	}

	h.svc.SetDiscord(s)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := h.svc.RecordDailyCheckin(ctx, m.GuildID, m.Author.ID); err != nil {
		h.logger.Debug("daily check-in skipped or failed", "user_id", m.Author.ID, "error", err)
	}
}

// HandlePointsCommand routes public /points subcommands (me, leaderboard, guide).
func (h *PointsHandler) HandlePointsCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	h.svc.SetDiscord(s)
	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		h.handleProfile(s, i, nil)
		return
	}

	sub := cmdData.Options[0]
	switch sub.Name {
	case "me":
		opts := common.OptionsToMap(sub.Options)
		target := common.ResolveTargetUser(s, cmdData, opts["member"])
		h.handleProfile(s, i, target)
	case "earn":
		h.handleHowToEarnEphemeral(s, i)
	case "leaderboard":
		h.handleLeaderboard(s, i)
	case "guide":
		h.handleGuideEphemeral(s, i)
	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown subcommand: `%s`", sub.Name))
	}
}

// HandlePointsStaffCommand routes Server Staff-only /points-staff subcommands (award, adjust, audit, setup, nsfw-channel, sweep-inactive, post-earn).
func (h *PointsHandler) HandlePointsStaffCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	h.svc.SetDiscord(s)
	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		common.RespondEphemeral(s, i, "Usage: `/points-staff award | adjust | audit | setup | nsfw-channel | sweep-inactive | post-earn`")
		return
	}

	sub := cmdData.Options[0]
	switch sub.Name {
	case "award":
		h.handleStaffAward(s, i, cmdData, sub)
	case "adjust":
		h.handleStaffAdjust(s, i, cmdData, sub)
	case "audit":
		h.handleStaffAudit(s, i, cmdData, sub)
	case "setup":
		h.handleStaffSetup(s, i, cmdData, sub)
	case "nsfw-channel":
		h.handleStaffNSFWChannel(s, i, cmdData, sub)
	case "sweep-inactive":
		h.handleStaffSweepInactive(s, i)
	case "post-earn":
		h.handleStaffPostEarn(s, i, cmdData, sub)
	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown staff subcommand: `%s`", sub.Name))
	}
}

// HandleComponentInteraction handles button clicks on the Community Points & Level guide message.
func (h *PointsHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	if i == nil || i.Interaction == nil || i.Type != discordgo.InteractionMessageComponent {
		return false
	}
	h.svc.SetDiscord(s)

	switch i.MessageComponentData().CustomID {
	case PointsMyProfileButtonID:
		h.handleProfile(s, i, nil)
		return true
	case PointsHowToEarnButtonID:
		h.handleHowToEarnEphemeral(s, i)
		return true
	case PointsLeaderboardButtonID:
		h.handleLeaderboard(s, i)
		return true
	default:
		return false
	}
}

func (h *PointsHandler) handleProfile(s *discordgo.Session, i *discordgo.InteractionCreate, target *discordgo.User) {
	if target == nil {
		if i.Member != nil && i.Member.User != nil {
			target = i.Member.User
		} else {
			target = i.User
		}
	}
	if target == nil {
		common.RespondEphemeral(s, i, "❌ Could not determine member identity.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	mp, err := h.svc.GetMemberPoints(ctx, i.GuildID, target.ID)
	if err != nil {
		h.logger.Error("failed to fetch member points", "user_id", target.ID, "error", err)
		common.RespondEphemeral(s, i, "❌ Failed to load Community Points profile.")
		return
	}

	// Ensure the member's stacked Discord level roles are synced
	h.svc.SyncMemberLevelRoles(i.GuildID, target.ID, mp.HighestLevel)

	recent, _ := h.svc.ListAuditLogs(ctx, i.GuildID, target.ID, 5)
	embed := BuildMemberProfileEmbed(target, mp, recent)
	respondEphemeralEmbeds(s, i, []*discordgo.MessageEmbed{embed})
}

func (h *PointsHandler) handleLeaderboard(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	leaders, err := h.svc.GetLeaderboard(ctx, i.GuildID, 10)
	if err != nil {
		h.logger.Error("failed to fetch points leaderboard", "error", err)
		common.RespondEphemeral(s, i, "❌ Failed to load the Community Points leaderboard.")
		return
	}

	embed := BuildLeaderboardEmbed(leaders)
	respondEphemeralEmbeds(s, i, []*discordgo.MessageEmbed{embed})
}

func (h *PointsHandler) handleGuideEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate) {
	embeds := BuildPointsGuideEmbeds(h.svc.Config())
	respondEphemeralEmbeds(s, i, embeds)
}

func (h *PointsHandler) handleHowToEarnEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate) {
	embed := BuildHowToEarnPointsEmbed()
	respondEphemeralEmbeds(s, i, []*discordgo.MessageEmbed{embed})
}

func (h *PointsHandler) handleStaffPostEarn(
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
	if targetChID == "" {
		common.RespondEphemeral(s, i, "❌ Could not determine the target channel.")
		return
	}

	embed := BuildHowToEarnPointsEmbed()
	components := BuildPointsGuideComponents()
	if _, err := s.ChannelMessageSendComplex(targetChID, &discordgo.MessageSend{
		Embeds:     []*discordgo.MessageEmbed{embed},
		Components: components,
	}); err != nil {
		h.logger.Error("failed to post how-to-earn-points embed", "channel_id", targetChID, "error", err)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to post embed to <#%s>: %v", targetChID, err))
		return
	}

	common.RespondEphemeral(s, i, fmt.Sprintf("✅ Posted the **How to Earn Community Points** embed in <#%s>.", targetChID))
}

func (h *PointsHandler) handleStaffAward(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	sub *discordgo.ApplicationCommandInteractionDataOption,
) {
	opts := common.OptionsToMap(sub.Options)
	target := common.ResolveTargetUser(s, cmdData, opts["member"])
	if target == nil || target.Bot {
		common.RespondEphemeral(s, i, "❌ Please select a valid human server member.")
		return
	}

	activityKey := ""
	if opt, ok := opts["activity"]; ok {
		activityKey = opt.StringValue()
	}
	var customPts int
	if opt, ok := opts["points"]; ok {
		customPts = int(opt.IntValue())
	}
	var note string
	if opt, ok := opts["note"]; ok {
		note = opt.StringValue()
	}

	actorID := callerUserID(i)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := h.svc.AwardActivity(ctx, i.GuildID, target.ID, actorID, activityKey, customPts, note)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not award points: %v", err))
		return
	}

	tier := domain.GetLevelTier(res.NewLevel)
	msg := fmt.Sprintf(
		"✅ Awarded **`%+d Points`** to <@%s> for **%s**!\n• **New Balance:** `%d Points`\n• **Community Level:** %s **%s**",
		res.AuditEntry.PointsDelta,
		target.ID,
		domain.FormatActivityLabel(activityKey),
		res.Member.Points,
		tier.Emoji,
		tier.FullName,
	)
	if res.LeveledUp {
		msg += fmt.Sprintf("\n🎉 **Level Up!** <@%s> unlocked **%s %s** and had their level roles updated!", target.ID, tier.Emoji, tier.FullName)
	}
	common.RespondEphemeral(s, i, msg)
}

func (h *PointsHandler) handleStaffAdjust(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	sub *discordgo.ApplicationCommandInteractionDataOption,
) {
	opts := common.OptionsToMap(sub.Options)
	target := common.ResolveTargetUser(s, cmdData, opts["member"])
	if target == nil || target.Bot {
		common.RespondEphemeral(s, i, "❌ Please select a valid human server member.")
		return
	}

	var delta int
	if opt, ok := opts["amount"]; ok {
		delta = int(opt.IntValue())
	}
	var reason string
	if opt, ok := opts["reason"]; ok {
		reason = opt.StringValue()
	}

	actorID := callerUserID(i)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := h.svc.AdjustPoints(ctx, i.GuildID, target.ID, actorID, delta, reason)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not adjust points: %v", err))
		return
	}

	tier := domain.GetLevelTier(res.NewLevel)
	common.RespondEphemeral(s, i, fmt.Sprintf(
		"⚖️ Adjusted <@%s> by **`%+d Points`** (*%s*).\n• **New Balance:** `%d Points`\n• **Unlocked Level:** %s **%s**",
		target.ID,
		delta,
		reason,
		res.Member.Points,
		tier.Emoji,
		tier.FullName,
	))
}

func (h *PointsHandler) handleStaffAudit(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	sub *discordgo.ApplicationCommandInteractionDataOption,
) {
	opts := common.OptionsToMap(sub.Options)
	filterUser := common.ResolveTargetUser(s, cmdData, opts["member"])
	filterUserID := ""
	if filterUser != nil {
		filterUserID = filterUser.ID
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	entries, err := h.svc.ListAuditLogs(ctx, i.GuildID, filterUserID, 15)
	if err != nil {
		h.logger.Error("failed to query points audit log", "error", err)
		common.RespondEphemeral(s, i, "❌ Failed to query Community Points audit logs.")
		return
	}

	embed := BuildAuditLogEmbed(entries, filterUser)
	respondEphemeralEmbeds(s, i, []*discordgo.MessageEmbed{embed})
}

func (h *PointsHandler) handleStaffSetup(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	sub *discordgo.ApplicationCommandInteractionDataOption,
) {
	opts := common.OptionsToMap(sub.Options)
	targetChID := ""
	if ch := common.ResolveTargetChannel(s, cmdData, opts["channel"]); ch != nil {
		targetChID = ch.ID
	}
	logChID := ""
	if logCh := common.ResolveTargetChannel(s, cmdData, opts["log_channel"]); logCh != nil {
		logChID = logCh.ID
	}
	createRoles := true
	if opt, ok := opts["create_roles"]; ok {
		createRoles = opt.BoolValue()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	chID, msgID, err := h.EnsurePointsSetup(ctx, s, i.GuildID, targetChID, logChID, createRoles)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to set up Community Points & Level guide: %v", err))
		return
	}

	cfg := h.svc.Config()
	common.RespondEphemeral(s, i, fmt.Sprintf(
		"✅ **Kink Utopia — Community Points & Level System** synchronized!\n"+
			"• **Guide Channel:** <#%s> (Message ID: `%s`)\n"+
			"• **Level 1 Role:** %s\n"+
			"• **Level 2 Role:** %s\n"+
			"• **Level 3 Role:** %s\n"+
			"• **Level 4 Role:** %s",
		chID, msgID,
		formatRoleMention(cfg.Level1RoleID),
		formatRoleMention(cfg.Level2RoleID),
		formatRoleMention(cfg.Level3RoleID),
		formatRoleMention(cfg.Level4RoleID),
	))
}

func (h *PointsHandler) handleStaffSweepInactive(s *discordgo.Session, i *discordgo.InteractionCreate) {
	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pausedCount, err := h.svc.SweepInactiveMemberPerks(ctx, guildID)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to run 14-day inactivity sweep: %v", err))
		return
	}

	common.RespondEphemeral(s, i, fmt.Sprintf(
		"✅ **14-Day Perk Maintenance Sweep Complete!**\n"+
			"• **Members with Level 2–4 Perks Paused (14+ Days Inactive):** `%d`\n"+
			"*(Points and unlocked levels remain saved and automatically restore on their next activity.)*",
		pausedCount,
	))
}

// BootstrapAllVerifiedMembersToLevel4 resolves or creates the Level 1–4 Discord roles, scans all
// current 18+ Verified human members in the server, awards them the points needed to reach 600 points,
// and assigns them the Level 4 (The Inner Circle) and stacked Level 1–3 Discord roles.
func (h *PointsHandler) BootstrapAllVerifiedMembersToLevel4(
	ctx context.Context,
	s *discordgo.Session,
	guildID, actorID string,
) (int, error) {
	if s == nil {
		return 0, fmt.Errorf("discord session is required")
	}
	guildID = strings.TrimSpace(guildID)
	if guildID == "" && h.cfg != nil {
		guildID = strings.TrimSpace(h.cfg.GuildID)
	}
	if guildID == "" {
		return 0, fmt.Errorf("guild_id is required")
	}

	h.svc.SetDiscord(s)
	pCfg := h.svc.Config()
	if pCfg.GuildID == "" {
		pCfg.GuildID = guildID
	}

	// Ensure Level 1–4 roles exist in Discord and are saved in points_config
	h.resolveOrCreateLevelRoles(s, guildID, &pCfg, true)
	if err := h.svc.UpdateConfig(ctx, pCfg); err != nil {
		h.logger.Warn("failed to persist resolved level roles during bootstrap", "error", err)
	}

	verifiedRoles := make(map[string]bool)
	spammerRole := ""
	if h.cfg != nil {
		if id := strings.TrimSpace(h.cfg.IDVerifiedRoleID); id != "" {
			verifiedRoles[id] = true
		}
		if id := strings.TrimSpace(h.cfg.VerifiedRoleID); id != "" {
			verifiedRoles[id] = true
		}
		spammerRole = strings.TrimSpace(h.cfg.SpammerRoleID)
	}

	after := ""
	upgraded := 0
	for {
		members, err := s.GuildMembers(guildID, after, 1000)
		if err != nil {
			return upgraded, fmt.Errorf("fetching guild members: %w", err)
		}
		if len(members) == 0 {
			break
		}

		for _, m := range members {
			if m == nil || m.User == nil || m.User.Bot {
				continue
			}

			isSpammer := false
			hasVerifiedRole := false
			for _, rid := range m.Roles {
				if spammerRole != "" && rid == spammerRole {
					isSpammer = true
					break
				}
				if verifiedRoles[rid] {
					hasVerifiedRole = true
				}
			}
			if isSpammer {
				continue
			}

			if !hasVerifiedRole && !h.svc.IsMemberIDVerified(ctx, guildID, m.User.ID) {
				continue
			}

			if _, bErr := h.svc.BootstrapMemberToLevel4(ctx, guildID, m.User.ID, actorID); bErr != nil {
				h.logger.Warn("failed to bootstrap member to Level 4",
					"user_id", m.User.ID,
					"username", m.User.Username,
					"error", bErr,
				)
				continue
			}
			upgraded++
		}

		if len(members) < 1000 {
			break
		}
		after = members[len(members)-1].User.ID
	}

	return upgraded, nil
}

// EnsurePointsSetup resolves or creates Level 1–4 roles, resolves or creates the Community Points channel,
// and posts or updates the official Kink Utopia Community Points & Level System guide embeds.
func (h *PointsHandler) EnsurePointsSetup(
	ctx context.Context,
	s *discordgo.Session,
	guildID, overrideChannelID, overrideLogChannelID string,
	createMissingRoles bool,
) (string, string, error) {
	h.svc.SetDiscord(s)
	pCfg := h.svc.Config()
	if pCfg.GuildID == "" {
		pCfg.GuildID = guildID
	}
	if overrideChannelID != "" {
		pCfg.ChannelID = overrideChannelID
	}
	if overrideLogChannelID != "" {
		pCfg.LogChannelID = overrideLogChannelID
	}
	if pCfg.LogChannelID == "" && h.cfg != nil && h.cfg.StaffAlertChannelID != "" {
		pCfg.LogChannelID = h.cfg.StaffAlertChannelID
	}

	h.resolveOrCreateLevelRoles(s, guildID, &pCfg, createMissingRoles)

	targetChID := strings.TrimSpace(pCfg.ChannelID)
	if targetChID == "" && h.cache != nil {
		for _, candidate := range []string{domain.DefaultPointsChannelName, "points-and-levels", "levels", "community-points"} {
			if id, ok := h.cache.GetChannelID(candidate); ok && id != "" {
				targetChID = id
				break
			}
		}
	}

	if targetChID == "" {
		_ = h.svc.UpdateConfig(ctx, pCfg)
		return "", "", domain.ErrPointsChannelNotConfigured
	}
	pCfg.ChannelID = targetChID

	embeds := BuildPointsGuideEmbeds(pCfg)
	components := BuildPointsGuideComponents()

	var msgID string
	if pCfg.GuideMessageID != "" {
		edited, err := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID:         pCfg.GuideMessageID,
			Channel:    targetChID,
			Embeds:     &embeds,
			Components: &components,
		})
		if err == nil && edited != nil {
			msgID = edited.ID
		}
	}
	if msgID == "" {
		sent, err := s.ChannelMessageSendComplex(targetChID, &discordgo.MessageSend{
			Embeds:     embeds,
			Components: components,
		})
		if err != nil {
			return targetChID, "", fmt.Errorf("posting points guide message: %w", err)
		}
		if sent != nil {
			msgID = sent.ID
		}
	}

	pCfg.GuideMessageID = msgID
	if err := h.svc.UpdateConfig(ctx, pCfg); err != nil {
		return targetChID, msgID, err
	}

	return targetChID, msgID, nil
}

func (h *PointsHandler) resolveOrCreateLevelRoles(
	s *discordgo.Session,
	guildID string,
	pCfg *domain.PointsConfig,
	createMissing bool,
) {
	roles, err := s.GuildRoles(guildID)
	if err == nil && h.cache != nil {
		h.cache.SyncRoles(roles)
	}

	for _, tier := range domain.AllLevelTiers {
		existingID := strings.TrimSpace(pCfg.RoleIDForLevel(tier.Level))
		if existingID != "" {
			continue
		}
		// Match against existing server roles by exact name or aliases
		for _, r := range roles {
			if r == nil {
				continue
			}
			norm := strings.ToLower(strings.TrimSpace(r.Name))
			if norm == strings.ToLower(tier.RoleName) {
				existingID = r.ID
				break
			}
			for _, alias := range tier.RoleAliases {
				if norm == alias {
					existingID = r.ID
					break
				}
			}
			if existingID != "" {
				break
			}
		}

		if existingID == "" && createMissing {
			hoist := false
			mentionable := false
			color := tier.Color
			created, createErr := s.GuildRoleCreate(guildID, &discordgo.RoleParams{
				Name:        tier.RoleName,
				Color:       &color,
				Hoist:       &hoist,
				Mentionable: &mentionable,
			})
			if createErr == nil && created != nil {
				existingID = created.ID
				if h.cache != nil {
					h.cache.SetRole(created.ID, created.Name)
				}
			}
		}

		if existingID != "" {
			pCfg.SetRoleIDForLevel(tier.Level, existingID)
		}
	}

	if h.onRolesRefreshed != nil {
		var all []string
		for lvl := domain.LevelCurious; lvl <= domain.LevelInnerCircle; lvl++ {
			if id := pCfg.RoleIDForLevel(lvl); id != "" {
				all = append(all, id)
			}
		}
		h.onRolesRefreshed(all, pCfg.Level4RoleID)
	}
}

func callerUserID(i *discordgo.InteractionCreate) string {
	if i == nil {
		return ""
	}
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID
	}
	if i.User != nil {
		return i.User.ID
	}
	return ""
}

func formatRoleMention(roleID string) string {
	if strings.TrimSpace(roleID) == "" {
		return "*Not configured*"
	}
	return fmt.Sprintf("<@&%s>", roleID)
}

func respondEphemeralEmbeds(s *discordgo.Session, i *discordgo.InteractionCreate, embeds []*discordgo.MessageEmbed) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: embeds,
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
	if err != nil {
		_, _ = s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Embeds: embeds,
			Flags:  discordgo.MessageFlagsEphemeral,
		})
	}
}
