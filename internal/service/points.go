package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// PointsDiscord defines the subset of Discord API operations required by PointsService.
type PointsDiscord interface {
	GuildMemberRoleAdd(guildID, userID, roleID string, options ...discordgo.RequestOption) error
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
	ChannelMessageEditComplex(m *discordgo.MessageEdit, options ...discordgo.RequestOption) (*discordgo.Message, error)
}

// PointsService coordinates Kink Utopia community points, automatic daily check-ins,
// staff activity awards, stacked level role assignments, and audit logging.
type PointsService struct {
	repo       domain.PointsRepository
	verifyRepo domain.VerificationRepository
	audit      domain.AuditRepository
	logger     *slog.Logger
	now        func() time.Time

	mu               sync.RWMutex
	discord          PointsDiscord
	cfg              domain.PointsConfig
	idVerifiedRoleID string
	dailyCheckin     map[string]string // "guildID:userID" -> "YYYY-MM-DD" (UTC)
	pausedPerks      map[string]bool   // "guildID:userID" -> true when Level 2–4 roles are paused for 14d inactivity
}

// NewPointsService constructs a new PointsService.
func NewPointsService(repo domain.PointsRepository, audit domain.AuditRepository, logger *slog.Logger) *PointsService {
	if logger == nil {
		logger = slog.Default()
	}
	return &PointsService{
		repo:         repo,
		audit:        audit,
		logger:       logger,
		now:          time.Now,
		dailyCheckin: make(map[string]string),
		pausedPerks:  make(map[string]bool),
	}
}

// SetNow overrides the clock function (used in unit tests).
func (s *PointsService) SetNow(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = fn
}

// SetDiscord attaches the Discord client used for role assignment and audit channel logging.
func (s *PointsService) SetDiscord(d PointsDiscord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discord = d
}

// SetVerificationGate configures the 18+ ID Verification repository and role ID so that
// Level 2+ Discord roles (Level 2 — The Socialite, Level 3 — The Devoted, Level 4 — The Inner Circle)
// are only assigned on Discord once a member has completed 18+ ID verification.
func (s *PointsService) SetVerificationGate(verifyRepo domain.VerificationRepository, idVerifiedRoleID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifyRepo = verifyRepo
	s.idVerifiedRoleID = strings.TrimSpace(idVerifiedRoleID)
}

// IsMemberIDVerified checks whether a member has completed 18+ ID verification (either recorded
// in the verification repository or holding the configured IDVerifiedRoleID in Discord).
// If no verification gate is configured on the service, it returns true.
func (s *PointsService) IsMemberIDVerified(ctx context.Context, guildID, userID string) bool {
	s.mu.RLock()
	vRepo := s.verifyRepo
	idRole := s.idVerifiedRoleID
	d := s.discord
	s.mu.RUnlock()

	if vRepo == nil && idRole == "" {
		return true
	}

	if vRepo != nil {
		if ver, err := vRepo.GetByUserID(ctx, guildID, userID); err == nil && ver != nil && ver.IsVerified {
			return true
		}
	}

	if idRole != "" && d != nil && guildID != "" && userID != "" {
		if memberFetcher, ok := d.(interface {
			GuildMember(guildID, userID string, options ...discordgo.RequestOption) (*discordgo.Member, error)
		}); ok {
			if m, err := memberFetcher.GuildMember(guildID, userID); err == nil && m != nil {
				for _, r := range m.Roles {
					if r == idRole {
						return true
					}
				}
			}
		}
	}

	return false
}

// Init loads persisted configuration from the database and merges any non-empty defaults from config.
func (s *PointsService) Init(ctx context.Context, d PointsDiscord, defaults domain.PointsConfig) error {
	s.mu.Lock()
	s.discord = d
	merged := defaults
	s.mu.Unlock()

	if s.repo != nil && defaults.GuildID != "" {
		dbCfg, err := s.repo.GetConfig(ctx, defaults.GuildID)
		if err != nil {
			return fmt.Errorf("loading points config: %w", err)
		}
		if dbCfg != nil {
			if dbCfg.ChannelID != "" {
				merged.ChannelID = dbCfg.ChannelID
			}
			if dbCfg.GuideMessageID != "" {
				merged.GuideMessageID = dbCfg.GuideMessageID
			}
			if dbCfg.LogChannelID != "" {
				merged.LogChannelID = dbCfg.LogChannelID
			}
			if dbCfg.Level1RoleID != "" {
				merged.Level1RoleID = dbCfg.Level1RoleID
			}
			if dbCfg.Level2RoleID != "" {
				merged.Level2RoleID = dbCfg.Level2RoleID
			}
			if dbCfg.Level3RoleID != "" {
				merged.Level3RoleID = dbCfg.Level3RoleID
			}
			if dbCfg.Level4RoleID != "" {
				merged.Level4RoleID = dbCfg.Level4RoleID
			}
		}
		_ = s.repo.SaveConfig(ctx, &merged)
	}

	s.mu.Lock()
	s.cfg = merged
	s.mu.Unlock()
	return nil
}

// Config returns a copy of the current in-memory PointsConfig.
func (s *PointsService) Config() domain.PointsConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// UpdateConfig persists and updates the guild's PointsConfig.
func (s *PointsService) UpdateConfig(ctx context.Context, cfg domain.PointsConfig) error {
	if s.repo != nil {
		if err := s.repo.SaveConfig(ctx, &cfg); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}

// RecordDailyCheckin awards 5 points for a member's first real message of the UTC day.
// Subsequent calls on the same UTC day return AlreadyCheckedIn: true without hitting the database.
func (s *PointsService) RecordDailyCheckin(ctx context.Context, guildID, userID string) (*domain.AwardResult, error) {
	guildID = strings.TrimSpace(guildID)
	userID = strings.TrimSpace(userID)
	if guildID == "" || userID == "" {
		return nil, domain.ErrTargetUserRequired
	}

	s.mu.RLock()
	nowUTC := s.now().UTC()
	cacheKey := guildID + ":" + userID
	todayKey := nowUTC.Format("2006-01-02")
	alreadyCached := s.dailyCheckin[cacheKey] == todayKey
	s.mu.RUnlock()

	if alreadyCached {
		return &domain.AwardResult{AlreadyCheckedIn: true}, nil
	}

	act, _ := domain.GetPointActivity(domain.ActivityDailyCheckin)
	res, err := s.repo.ApplyPointsTransaction(
		ctx,
		guildID,
		userID,
		"system",
		domain.ActivityDailyCheckin,
		act.DefaultPoints,
		"Automatic daily activity/check-in",
		&nowUTC,
	)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.dailyCheckin[cacheKey] = todayKey
	delete(s.pausedPerks, cacheKey)
	s.mu.Unlock()

	if res.AlreadyCheckedIn {
		return res, nil
	}

	s.logSystemAudit(ctx, "system", userID, fmt.Sprintf(
		"points_daily_checkin:+%d (total=%d, level=%d)",
		act.DefaultPoints, res.Member.Points, res.NewLevel,
	))

	s.SyncMemberLevelRoles(guildID, userID, res.NewLevel)
	if res.LeveledUp {
		s.postAuditEmbed(res, "system")
	}

	return res, nil
}

// AwardActivity awards points for an official Kink Utopia activity (Staff triggered).
func (s *PointsService) AwardActivity(
	ctx context.Context,
	guildID, userID, actorID, activityKey string,
	customPoints int,
	note string,
) (*domain.AwardResult, error) {
	guildID = strings.TrimSpace(guildID)
	userID = strings.TrimSpace(userID)
	actorID = strings.TrimSpace(actorID)
	if guildID == "" || userID == "" {
		return nil, domain.ErrTargetUserRequired
	}

	act, ok := domain.GetPointActivity(activityKey)
	if !ok || act.Key == domain.ActivityStaffAdjustment {
		return nil, domain.ErrInvalidActivity
	}

	points := act.DefaultPoints
	if act.Key == domain.ActivityExceptionalContribution {
		if customPoints != 0 {
			if customPoints < act.MinPoints || customPoints > act.MaxPoints {
				return nil, fmt.Errorf("%w: exceptional contribution must be between %d and %d points", domain.ErrInvalidPointsAmount, act.MinPoints, act.MaxPoints)
			}
			points = customPoints
		}
	} else if customPoints != 0 && customPoints != act.DefaultPoints {
		return nil, fmt.Errorf("%w: %s awards a fixed %d points", domain.ErrInvalidPointsAmount, act.Label, act.DefaultPoints)
	}

	reason := strings.TrimSpace(note)
	if reason == "" {
		reason = act.Label
	}

	res, err := s.repo.ApplyPointsTransaction(ctx, guildID, userID, actorID, act.Key, points, reason, nil)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	delete(s.pausedPerks, guildID+":"+userID)
	s.mu.Unlock()

	s.logSystemAudit(ctx, actorID, userID, fmt.Sprintf(
		"points_award:%s +%d (total=%d, level=%d, note=%q)",
		act.Key, points, res.Member.Points, res.NewLevel, reason,
	))

	s.SyncMemberLevelRoles(guildID, userID, res.NewLevel)
	s.postAuditEmbed(res, actorID)

	return res, nil
}

// AwardChallengePoints awards points for Tasking Challenge daily approvals (+5) or
// full 30-day completion bonuses (+50), syncing community level roles and logging to the points audit channel.
func (s *PointsService) AwardChallengePoints(
	ctx context.Context,
	guildID, userID, actorID, activityKey string,
	points int,
	reason string,
) (*domain.AwardResult, error) {
	guildID = strings.TrimSpace(guildID)
	userID = strings.TrimSpace(userID)
	actorID = strings.TrimSpace(actorID)
	if guildID == "" || userID == "" {
		return nil, domain.ErrTargetUserRequired
	}
	if points <= 0 {
		return nil, domain.ErrInvalidPointsAmount
	}
	if strings.TrimSpace(activityKey) == "" {
		activityKey = domain.ActivityTaskingChallengeDaily
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = domain.FormatActivityLabel(activityKey)
	}

	res, err := s.repo.ApplyPointsTransaction(ctx, guildID, userID, actorID, activityKey, points, reason, nil)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	delete(s.pausedPerks, guildID+":"+userID)
	s.mu.Unlock()

	s.logSystemAudit(ctx, actorID, userID, fmt.Sprintf(
		"points_challenge:%s +%d (total=%d, level=%d, note=%q)",
		activityKey, points, res.Member.Points, res.NewLevel, reason,
	))

	s.SyncMemberLevelRoles(guildID, userID, res.NewLevel)
	s.postAuditEmbed(res, actorID)

	return res, nil
}

// AdjustPoints adds or removes points as a manual staff review/adjustment.
// Per Kink Utopia rules, once a level is unlocked it remains unlocked even if points are removed.
func (s *PointsService) AdjustPoints(
	ctx context.Context,
	guildID, userID, actorID string,
	delta int,
	reason string,
) (*domain.AwardResult, error) {
	guildID = strings.TrimSpace(guildID)
	userID = strings.TrimSpace(userID)
	actorID = strings.TrimSpace(actorID)
	if guildID == "" || userID == "" {
		return nil, domain.ErrTargetUserRequired
	}
	if delta == 0 {
		return nil, fmt.Errorf("%w: adjustment amount cannot be zero", domain.ErrInvalidPointsAmount)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Staff point review/adjustment"
	}

	res, err := s.repo.ApplyPointsTransaction(ctx, guildID, userID, actorID, domain.ActivityStaffAdjustment, delta, reason, nil)
	if err != nil {
		return nil, err
	}

	s.logSystemAudit(ctx, actorID, userID, fmt.Sprintf(
		"points_adjust:%+d (total=%d, level=%d, reason=%q)",
		delta, res.Member.Points, res.NewLevel, reason,
	))

	s.SyncMemberLevelRoles(guildID, userID, res.NewLevel)
	s.postAuditEmbed(res, actorID)

	return res, nil
}

// GetMemberPoints returns the member's current point balance and unlocked level.
func (s *PointsService) GetMemberPoints(ctx context.Context, guildID, userID string) (*domain.MemberPoints, error) {
	return s.repo.GetMemberPoints(ctx, guildID, userID)
}

// GetLeaderboard returns the top members by points for the guild.
func (s *PointsService) GetLeaderboard(ctx context.Context, guildID string, limit int) ([]*domain.MemberPoints, error) {
	return s.repo.GetLeaderboard(ctx, guildID, limit)
}

// ListAuditLogs returns recent point audit log entries for staff overview.
func (s *PointsService) ListAuditLogs(ctx context.Context, guildID, filterUserID string, limit int) ([]*domain.PointsAuditEntry, error) {
	return s.repo.ListAuditLogs(ctx, guildID, filterUserID, limit)
}

// SyncMemberLevelRoles stacks all configured Discord level roles up to highestLevel (Level 1 .. highestLevel).
// Level 1 (The Curious) is assigned to all members. Level 2+ roles (The Socialite, The Devoted, The Inner Circle)
// are only assigned on Discord once the member is 18+ ID Verified AND active within the 14-day PerkMaintenanceWindow.
// If a member is inactive for more than 14 days, their Level 2–4 Discord roles are temporarily removed
// (while their points and unlocked level remain saved) and are automatically restored on their next activity.
func (s *PointsService) SyncMemberLevelRoles(guildID, userID string, highestLevel int) []string {
	s.mu.RLock()
	d := s.discord
	cfg := s.cfg
	s.mu.RUnlock()

	if d == nil || guildID == "" || userID == "" {
		return nil
	}
	if highestLevel < domain.LevelCurious {
		highestLevel = domain.LevelCurious
	}
	if highestLevel > domain.LevelInnerCircle {
		highestLevel = domain.LevelInnerCircle
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	idVerified := s.IsMemberIDVerified(ctx, guildID, userID)
	perkActive := s.IsMemberPerkActive(ctx, guildID, userID)

	maxAllowedDiscordLevel := highestLevel
	if !idVerified || !perkActive {
		maxAllowedDiscordLevel = domain.LevelCurious
	}

	var assigned []string
	for lvl := domain.LevelCurious; lvl <= maxAllowedDiscordLevel; lvl++ {
		roleID := strings.TrimSpace(cfg.RoleIDForLevel(lvl))
		if roleID == "" {
			continue
		}
		if err := d.GuildMemberRoleAdd(guildID, userID, roleID); err != nil {
			s.logger.Warn("failed to assign community level role",
				"guild_id", guildID,
				"user_id", userID,
				"level", lvl,
				"role_id", roleID,
				"error", err,
			)
			continue
		}
		assigned = append(assigned, roleID)
	}

	// If the member is not 18+ ID Verified or is inactive > 14 days, ensure any Level 2–4 Discord roles are temporarily removed
	if !idVerified || !perkActive {
		if roleRemover, ok := d.(interface {
			GuildMemberRoleRemove(guildID, userID, roleID string, options ...discordgo.RequestOption) error
		}); ok {
			for lvl := domain.LevelSocialite; lvl <= domain.LevelInnerCircle; lvl++ {
				roleID := strings.TrimSpace(cfg.RoleIDForLevel(lvl))
				if roleID != "" {
					_ = roleRemover.GuildMemberRoleRemove(guildID, userID, roleID)
				}
			}
		}
	}

	return assigned
}

// IsMemberPerkActive checks whether a member has been active within the 14-day PerkMaintenanceWindow.
func (s *PointsService) IsMemberPerkActive(ctx context.Context, guildID, userID string) bool {
	if s.repo == nil {
		return true
	}
	s.mu.RLock()
	nowUTC := s.now().UTC()
	s.mu.RUnlock()

	mp, err := s.repo.GetMemberPoints(ctx, guildID, userID)
	if err != nil || mp == nil {
		return true
	}
	return mp.IsPerkActive(nowUTC)
}

// SweepInactiveMemberPerks checks for members with Level 2+ who have had no server activity
// in the past 14 days (domain.PerkMaintenanceWindow) and temporarily removes their Level 2–4
// Discord roles while keeping their points and unlocked level intact in PostgreSQL.
func (s *PointsService) SweepInactiveMemberPerks(ctx context.Context, guildID string) (int, error) {
	if s.repo == nil || strings.TrimSpace(guildID) == "" {
		return 0, nil
	}

	s.mu.RLock()
	nowUTC := s.now().UTC()
	s.mu.RUnlock()

	cutoff := nowUTC.Add(-domain.PerkMaintenanceWindow)
	inactiveList, err := s.repo.ListInactiveMembers(ctx, guildID, cutoff)
	if err != nil {
		return 0, err
	}

	pausedCount := 0
	for _, mp := range inactiveList {
		if mp == nil || mp.HighestLevel < domain.LevelSocialite {
			continue
		}
		if mp.IsPerkActive(nowUTC) {
			continue
		}

		cacheKey := guildID + ":" + mp.UserID
		s.mu.RLock()
		alreadyPaused := s.pausedPerks[cacheKey]
		s.mu.RUnlock()

		// SyncMemberLevelRoles sees IsPerkActive == false and removes Level 2–4 Discord roles while keeping Level 1
		s.SyncMemberLevelRoles(guildID, mp.UserID, mp.HighestLevel)

		if !alreadyPaused {
			s.mu.Lock()
			s.pausedPerks[cacheKey] = true
			s.mu.Unlock()

			s.logSystemAudit(ctx, "system", mp.UserID, fmt.Sprintf(
				"points_perks_paused_inactivity:14d (points=%d, highest_level=%d)",
				mp.Points, mp.HighestLevel,
			))
		}
		pausedCount++
	}

	return pausedCount, nil
}

// StartInactivitySweepWorker runs a background goroutine that periodically sweeps inactive
// members (> 14 days without activity) to pause their Level 2–4 Discord role perks until they are active again.
func (s *PointsService) StartInactivitySweepWorker(ctx context.Context, guildID string, interval time.Duration) {
	if strings.TrimSpace(guildID) == "" {
		return
	}
	if interval <= 0 {
		interval = 6 * time.Hour
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweepCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				paused, err := s.SweepInactiveMemberPerks(sweepCtx, guildID)
				cancel()
				if err != nil {
					s.logger.Warn("periodic community points inactivity sweep failed", "guild_id", guildID, "error", err)
				} else if paused > 0 {
					s.logger.Info("periodic community points inactivity sweep completed", "guild_id", guildID, "paused_members", paused)
				}
			}
		}
	}()
}

// BootstrapMemberToLevel4 ensures a member has at least 600 points (Level 4 — The Inner Circle),
// refreshes their activity timestamp, and assigns their stacked Level 1–4 Discord roles.
func (s *PointsService) BootstrapMemberToLevel4(
	ctx context.Context,
	guildID, userID, actorID string,
) (*domain.AwardResult, error) {
	guildID = strings.TrimSpace(guildID)
	userID = strings.TrimSpace(userID)
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		actorID = "system_bootstrap"
	}
	if guildID == "" || userID == "" {
		return nil, domain.ErrTargetUserRequired
	}

	cur, err := s.repo.GetMemberPoints(ctx, guildID, userID)
	if err != nil {
		return nil, err
	}

	delta := domain.PointsThresholdLevel4 - cur.Points
	if delta < 0 {
		delta = 0
	}

	res, err := s.repo.ApplyPointsTransaction(
		ctx,
		guildID,
		userID,
		actorID,
		domain.ActivityStaffAdjustment,
		delta,
		"One-off Level 4 bootstrap: Granted 600 points & Level 4 — The Inner Circle",
		nil,
	)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	delete(s.pausedPerks, guildID+":"+userID)
	s.mu.Unlock()

	s.SyncMemberLevelRoles(guildID, userID, domain.LevelInnerCircle)
	return res, nil
}

func (s *PointsService) logSystemAudit(ctx context.Context, actorID, targetID, action string) {
	if s.audit == nil {
		return
	}
	if err := s.audit.LogAudit(ctx, actorID, targetID, action); err != nil {
		s.logger.Warn("failed to record points audit log entry", "error", err)
	}
}

func (s *PointsService) postAuditEmbed(res *domain.AwardResult, actorID string) {
	if res == nil || res.Member == nil || res.AuditEntry == nil {
		return
	}

	s.mu.RLock()
	d := s.discord
	logChID := strings.TrimSpace(s.cfg.LogChannelID)
	s.mu.RUnlock()

	if d == nil || logChID == "" {
		return
	}

	entry := res.AuditEntry
	tier := domain.GetLevelTier(res.NewLevel)
	actorDisplay := "🤖 Automatic System"
	if actorID != "" && actorID != "system" {
		actorDisplay = fmt.Sprintf("<@%s>", actorID)
	}

	color := 0x9B59B6
	if entry.PointsDelta < 0 {
		color = 0xED4245
	} else if res.LeveledUp {
		color = 0xF1C40F
	}

	title := "🌙 Community Points Audit Log"
	if res.LeveledUp {
		title = fmt.Sprintf("🎉 Community Level Unlocked • %s %s", tier.Emoji, tier.FullName)
	}

	embed := &discordgo.MessageEmbed{
		Title: title,
		Color: color,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Member",
				Value:  fmt.Sprintf("<@%s> (`%s`)", entry.UserID, entry.UserID),
				Inline: true,
			},
			{
				Name:   "Recorded By",
				Value:  actorDisplay,
				Inline: true,
			},
			{
				Name:   "Activity",
				Value:  domain.FormatActivityLabel(entry.ActivityKey),
				Inline: true,
			},
			{
				Name:   "Points Change",
				Value:  fmt.Sprintf("`%+d pts` → **%d Points**", entry.PointsDelta, entry.PointsAfter),
				Inline: true,
			},
			{
				Name:   "Community Level",
				Value:  fmt.Sprintf("%s **%s**", tier.Emoji, tier.FullName),
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Community Points & Level Audit",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	if entry.Reason != "" {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name:   "Notes / Reason",
			Value:  entry.Reason,
			Inline: false,
		})
	}

	_, _ = d.ChannelMessageSendComplex(logChID, &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{embed},
	})
}
