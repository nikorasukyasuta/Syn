package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
	"syn/internal/service"
)

type fakePointsRepo struct {
	mu      sync.Mutex
	cfg     map[string]*domain.PointsConfig
	members map[string]*domain.MemberPoints
	logs    []*domain.PointsAuditEntry
}

func newFakePointsRepo() *fakePointsRepo {
	return &fakePointsRepo{
		cfg:     make(map[string]*domain.PointsConfig),
		members: make(map[string]*domain.MemberPoints),
	}
}

func (r *fakePointsRepo) SaveConfig(_ context.Context, cfg *domain.PointsConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cfg
	r.cfg[cfg.GuildID] = &cp
	return nil
}

func (r *fakePointsRepo) GetConfig(_ context.Context, guildID string) (*domain.PointsConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.cfg[guildID]; ok {
		cp := *c
		return &cp, nil
	}
	return nil, nil
}

func (r *fakePointsRepo) GetMemberPoints(_ context.Context, guildID, userID string) (*domain.MemberPoints, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := guildID + ":" + userID
	if m, ok := r.members[key]; ok {
		cp := *m
		return &cp, nil
	}
	return &domain.MemberPoints{
		GuildID:      guildID,
		UserID:       userID,
		Points:       0,
		HighestLevel: domain.LevelCurious,
		UpdatedAt:    time.Now().UTC(),
	}, nil
}

func (r *fakePointsRepo) ApplyPointsTransaction(
	_ context.Context,
	guildID, userID, actorID, activityKey string,
	delta int,
	reason string,
	checkinDate *time.Time,
) (*domain.AwardResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := guildID + ":" + userID
	cur, ok := r.members[key]
	if !ok {
		cur = &domain.MemberPoints{
			GuildID:      guildID,
			UserID:       userID,
			Points:       0,
			HighestLevel: domain.LevelCurious,
		}
	}

	if checkinDate != nil && cur.LastCheckinDate != nil {
		if cur.LastCheckinDate.UTC().Format("2006-01-02") == checkinDate.UTC().Format("2006-01-02") {
			cp := *cur
			return &domain.AwardResult{
				Member:           &cp,
				PreviousLevel:    cur.HighestLevel,
				NewLevel:         cur.HighestLevel,
				LeveledUp:        false,
				AlreadyCheckedIn: true,
			}, nil
		}
	}

	prevLevel := cur.HighestLevel
	newPoints := cur.Points + delta
	if newPoints < 0 {
		newPoints = 0
	}
	calcLevel := domain.LevelForPoints(newPoints)
	newHighest := prevLevel
	if calcLevel > newHighest {
		newHighest = calcLevel
	}

	now := time.Now().UTC()
	cur.Points = newPoints
	cur.HighestLevel = newHighest
	cur.UpdatedAt = now
	if checkinDate != nil {
		d := checkinDate.UTC()
		cur.LastCheckinDate = &d
	}
	r.members[key] = cur

	entry := &domain.PointsAuditEntry{
		ID:          fmt.Sprintf("audit_%d", len(r.logs)+1),
		GuildID:     guildID,
		UserID:      userID,
		ActorID:     actorID,
		ActivityKey: activityKey,
		PointsDelta: delta,
		PointsAfter: newPoints,
		LevelBefore: prevLevel,
		LevelAfter:  newHighest,
		Reason:      reason,
		CreatedAt:   now,
	}
	r.logs = append([]*domain.PointsAuditEntry{entry}, r.logs...)

	cp := *cur
	return &domain.AwardResult{
		Member:           &cp,
		AuditEntry:       entry,
		PreviousLevel:    prevLevel,
		NewLevel:         newHighest,
		LeveledUp:        newHighest > prevLevel,
		AlreadyCheckedIn: false,
	}, nil
}

func (r *fakePointsRepo) GetLeaderboard(_ context.Context, guildID string, limit int) ([]*domain.MemberPoints, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []*domain.MemberPoints
	for _, m := range r.members {
		if m.GuildID == guildID {
			cp := *m
			list = append(list, &cp)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].Points > list[j].Points
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

func (r *fakePointsRepo) ListAuditLogs(_ context.Context, guildID, filterUserID string, limit int) ([]*domain.PointsAuditEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.PointsAuditEntry
	for _, e := range r.logs {
		if e.GuildID != guildID {
			continue
		}
		if filterUserID != "" && e.UserID != filterUserID {
			continue
		}
		cp := *e
		out = append(out, &cp)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *fakePointsRepo) ListInactiveMembers(_ context.Context, guildID string, inactiveBefore time.Time) ([]*domain.MemberPoints, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.MemberPoints
	for _, m := range r.members {
		if m.GuildID != guildID || m.HighestLevel < domain.LevelSocialite {
			continue
		}
		if m.LastActivityAt().Before(inactiveBefore) {
			cp := *m
			out = append(out, &cp)
		}
	}
	return out, nil
}

type fakePointsDiscord struct {
	mu        sync.Mutex
	userRoles map[string][]string
	sentMsgs  []*discordgo.MessageSend
}

func newFakePointsDiscord() *fakePointsDiscord {
	return &fakePointsDiscord{
		userRoles: make(map[string][]string),
	}
}

func (d *fakePointsDiscord) GuildMemberRoleAdd(_, userID, roleID string, _ ...discordgo.RequestOption) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, existing := range d.userRoles[userID] {
		if existing == roleID {
			return nil
		}
	}
	d.userRoles[userID] = append(d.userRoles[userID], roleID)
	return nil
}

func (d *fakePointsDiscord) GuildMemberRoleRemove(_, userID, roleID string, _ ...discordgo.RequestOption) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	roles := d.userRoles[userID]
	filtered := roles[:0]
	for _, r := range roles {
		if r != roleID {
			filtered = append(filtered, r)
		}
	}
	d.userRoles[userID] = filtered
	return nil
}

func (d *fakePointsDiscord) GuildMember(_, userID string, _ ...discordgo.RequestOption) (*discordgo.Member, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := append([]string(nil), d.userRoles[userID]...)
	return &discordgo.Member{
		User:  &discordgo.User{ID: userID},
		Roles: cp,
	}, nil
}

func (d *fakePointsDiscord) ChannelMessageSendComplex(_ string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sentMsgs = append(d.sentMsgs, data)
	return &discordgo.Message{ID: "msg_audit_1"}, nil
}

func (d *fakePointsDiscord) ChannelMessageEditComplex(_ *discordgo.MessageEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	return &discordgo.Message{ID: "msg_edit_1"}, nil
}

type fakeAuditLogger struct {
	mu      sync.Mutex
	entries []string
}

func (a *fakeAuditLogger) LogAudit(_ context.Context, actorID, targetID, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, fmt.Sprintf("%s->%s:%s", actorID, targetID, action))
	return nil
}

func TestPointsService_DailyCheckinAndNextDayRollover(t *testing.T) {
	t.Parallel()

	repo := newFakePointsRepo()
	audit := &fakeAuditLogger{}
	disc := newFakePointsDiscord()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	svc := service.NewPointsService(repo, audit, logger)
	day1 := time.Date(2026, 11, 10, 14, 0, 0, 0, time.UTC)
	svc.SetNow(func() time.Time { return day1 })

	_ = svc.Init(context.Background(), disc, domain.PointsConfig{
		GuildID:      "guild_1",
		Level1RoleID: "role_lvl_1",
		Level2RoleID: "role_lvl_2",
		Level3RoleID: "role_lvl_3",
		Level4RoleID: "role_lvl_4",
	})

	// First message on Day 1 awards 5 points and assigns Level 1 role
	res1, err := svc.RecordDailyCheckin(context.Background(), "guild_1", "user_1")
	if err != nil {
		t.Fatalf("unexpected error on first daily check-in: %v", err)
	}
	if res1.AlreadyCheckedIn {
		t.Fatal("expected first daily check-in to succeed")
	}
	if res1.Member.Points != 5 {
		t.Fatalf("expected 5 points, got %d", res1.Member.Points)
	}

	// Second message on Day 1 is capped (no extra points)
	res2, err := svc.RecordDailyCheckin(context.Background(), "guild_1", "user_1")
	if err != nil {
		t.Fatalf("unexpected error on second daily check-in: %v", err)
	}
	if !res2.AlreadyCheckedIn {
		t.Fatal("expected second check-in on same UTC day to report AlreadyCheckedIn=true")
	}

	// Advance clock to Day 2 UTC -> awards another 5 points (total 10)
	day2 := day1.Add(24 * time.Hour)
	svc.SetNow(func() time.Time { return day2 })
	res3, err := svc.RecordDailyCheckin(context.Background(), "guild_1", "user_1")
	if err != nil {
		t.Fatalf("unexpected error on Day 2 check-in: %v", err)
	}
	if res3.AlreadyCheckedIn || res3.Member.Points != 10 {
		t.Fatalf("expected 10 points on Day 2, got %+v", res3.Member)
	}
}

func TestPointsService_LevelProgressionRoleStackingAndPermanentUnlock(t *testing.T) {
	t.Parallel()

	repo := newFakePointsRepo()
	audit := &fakeAuditLogger{}
	disc := newFakePointsDiscord()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	svc := service.NewPointsService(repo, audit, logger)
	_ = svc.Init(context.Background(), disc, domain.PointsConfig{
		GuildID:      "guild_1",
		LogChannelID: "ch_points_log",
		Level1RoleID: "role_lvl_1",
		Level2RoleID: "role_lvl_2",
		Level3RoleID: "role_lvl_3",
		Level4RoleID: "role_lvl_4",
	})

	ctx := context.Background()

	// Validate exceptional_contribution bounds (must be 10..25)
	if _, err := svc.AwardActivity(ctx, "guild_1", "user_42", "staff_1", domain.ActivityExceptionalContribution, 50, "too high"); !errors.Is(err, domain.ErrInvalidPointsAmount) {
		t.Fatalf("expected ErrInvalidPointsAmount for 50 pts on exceptional_contribution, got %v", err)
	}

	// Award 4 server events (4 * 25 = 100 pts) -> Unlocks Level 2 (The Socialite)
	for i := 0; i < 4; i++ {
		_, err := svc.AwardActivity(ctx, "guild_1", "user_42", "staff_1", domain.ActivityServerEvent, 0, "Event participation")
		if err != nil {
			t.Fatalf("unexpected award error: %v", err)
		}
	}

	mp, _ := svc.GetMemberPoints(ctx, "guild_1", "user_42")
	if mp.Points != 100 || mp.HighestLevel != domain.LevelSocialite {
		t.Fatalf("expected 100 pts & Level 2, got %d pts & level %d", mp.Points, mp.HighestLevel)
	}

	// Adjust +500 pts -> 600 pts -> Unlocks Level 4 (The Inner Circle) and stacks roles 1, 2, 3, 4
	resLvl4, err := svc.AdjustPoints(ctx, "guild_1", "user_42", "staff_1", 500, "Milestone grant")
	if err != nil {
		t.Fatalf("unexpected adjust error: %v", err)
	}
	if !resLvl4.LeveledUp || resLvl4.NewLevel != domain.LevelInnerCircle {
		t.Fatalf("expected Level 4 unlock, got level %d", resLvl4.NewLevel)
	}

	disc.mu.Lock()
	roles := disc.userRoles["user_42"]
	disc.mu.Unlock()
	if len(roles) != 4 {
		t.Fatalf("expected all 4 stacked level roles to be assigned, got %v", roles)
	}

	// Remove 450 points -> balance drops to 150, but per rule "Once a level is unlocked, it remains unlocked"
	resDeduct, err := svc.AdjustPoints(ctx, "guild_1", "user_42", "staff_1", -450, "Point correction")
	if err != nil {
		t.Fatalf("unexpected deduct error: %v", err)
	}
	if resDeduct.Member.Points != 150 {
		t.Fatalf("expected 150 points after deduction, got %d", resDeduct.Member.Points)
	}
	if resDeduct.Member.HighestLevel != domain.LevelInnerCircle {
		t.Fatalf("expected HighestLevel to remain Level 4 (Inner Circle), got %d", resDeduct.Member.HighestLevel)
	}

	// Verify audit logs were recorded
	logs, err := svc.ListAuditLogs(ctx, "guild_1", "user_42", 10)
	if err != nil || len(logs) != 6 {
		t.Fatalf("expected 6 audit log entries for user_42, got %d (err=%v)", len(logs), err)
	}
}

func TestPointsService_IDVerificationGateOnLevel2PlusRoles(t *testing.T) {
	t.Parallel()

	repo := newFakePointsRepo()
	disc := newFakePointsDiscord()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	svc := service.NewPointsService(repo, nil, logger)
	svc.SetVerificationGate(nil, "role_id_verified")
	_ = svc.Init(context.Background(), disc, domain.PointsConfig{
		GuildID:      "guild_1",
		Level1RoleID: "role_lvl_1",
		Level2RoleID: "role_lvl_2",
		Level3RoleID: "role_lvl_3",
		Level4RoleID: "role_lvl_4",
	})

	ctx := context.Background()

	// Member earns 150 points (unlocks Level 2 in database), but is NOT yet 18+ ID Verified
	res, err := svc.AdjustPoints(ctx, "guild_1", "user_unverified", "staff_1", 150, "Initial points")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.NewLevel != domain.LevelSocialite {
		t.Fatalf("expected Level 2 unlocked in DB, got %d", res.NewLevel)
	}

	disc.mu.Lock()
	rolesBeforeVerify := append([]string(nil), disc.userRoles["user_unverified"]...)
	disc.mu.Unlock()
	if len(rolesBeforeVerify) != 1 || rolesBeforeVerify[0] != "role_lvl_1" {
		t.Fatalf("expected only Level 1 Discord role before 18+ ID verification, got %v", rolesBeforeVerify)
	}

	// Now grant 18+ ID Verified role and sync community level roles
	_ = disc.GuildMemberRoleAdd("guild_1", "user_unverified", "role_id_verified")
	svc.SyncMemberLevelRoles("guild_1", "user_unverified", res.NewLevel)

	disc.mu.Lock()
	rolesAfterVerify := append([]string(nil), disc.userRoles["user_unverified"]...)
	disc.mu.Unlock()
	hasLvl2 := false
	for _, r := range rolesAfterVerify {
		if r == "role_lvl_2" {
			hasLvl2 = true
		}
	}
	if !hasLvl2 {
		t.Fatalf("expected Level 2 role to be assigned once 18+ ID verified, got %v", rolesAfterVerify)
	}
}

func TestPointsService_InactivityPauseAndAutoRestore_AndBootstrapLevel4(t *testing.T) {
	t.Parallel()

	repo := newFakePointsRepo()
	disc := newFakePointsDiscord()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	svc := service.NewPointsService(repo, nil, logger)
	_ = svc.Init(context.Background(), disc, domain.PointsConfig{
		GuildID:      "guild_1",
		Level1RoleID: "role_lvl_1",
		Level2RoleID: "role_lvl_2",
		Level3RoleID: "role_lvl_3",
		Level4RoleID: "role_lvl_4",
	})

	baseTime := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	svc.SetNow(func() time.Time { return baseTime })

	ctx := context.Background()

	// 1. Bootstrap member to Level 4 (600 points + roles 1..4)
	res, err := svc.BootstrapMemberToLevel4(ctx, "guild_1", "user_boot", "admin_1")
	if err != nil {
		t.Fatalf("unexpected bootstrap error: %v", err)
	}
	if res.Member.Points != 600 || res.Member.HighestLevel != domain.LevelInnerCircle {
		t.Fatalf("expected 600 points & Level 4 after bootstrap, got %d pts & level %d", res.Member.Points, res.Member.HighestLevel)
	}

	// Manually align the fake repo's UpdatedAt to baseTime
	repo.mu.Lock()
	repo.members["guild_1:user_boot"].UpdatedAt = baseTime
	repo.mu.Unlock()

	disc.mu.Lock()
	if len(disc.userRoles["user_boot"]) != 4 {
		disc.mu.Unlock()
		t.Fatalf("expected all 4 roles after bootstrap, got %v", disc.userRoles["user_boot"])
	}
	disc.mu.Unlock()

	// 2. Advance clock by 15 days (> 14-day PerkMaintenanceWindow) and run inactivity sweep
	after15Days := baseTime.Add(15 * 24 * time.Hour)
	svc.SetNow(func() time.Time { return after15Days })

	paused, err := svc.SweepInactiveMemberPerks(ctx, "guild_1")
	if err != nil {
		t.Fatalf("unexpected sweep error: %v", err)
	}
	if paused != 1 {
		t.Fatalf("expected 1 member to have perks paused after 15 days inactive, got %d", paused)
	}

	// Points & HighestLevel remain 600 & Level 4 in database, but Level 2–4 Discord roles are removed
	mp, _ := svc.GetMemberPoints(ctx, "guild_1", "user_boot")
	if mp.Points != 600 || mp.HighestLevel != domain.LevelInnerCircle {
		t.Fatalf("expected points (600) and HighestLevel (4) to remain saved during inactivity pause, got %d pts & level %d", mp.Points, mp.HighestLevel)
	}
	disc.mu.Lock()
	rolesWhilePaused := append([]string(nil), disc.userRoles["user_boot"]...)
	disc.mu.Unlock()
	if len(rolesWhilePaused) != 1 || rolesWhilePaused[0] != "role_lvl_1" {
		t.Fatalf("expected only Level 1 role while perks paused for inactivity, got %v", rolesWhilePaused)
	}

	// 3. Member sends a message on day 15 -> daily check-in automatically restores all unlocked Level 1–4 roles!
	repo.mu.Lock()
	// Make fake repo use after15Days on next transaction
	repo.mu.Unlock()
	if _, err := svc.RecordDailyCheckin(ctx, "guild_1", "user_boot"); err != nil {
		t.Fatalf("unexpected daily check-in error: %v", err)
	}

	disc.mu.Lock()
	rolesRestored := append([]string(nil), disc.userRoles["user_boot"]...)
	disc.mu.Unlock()
	if len(rolesRestored) != 4 {
		t.Fatalf("expected all 4 unlocked level roles to be automatically restored upon activity, got %v", rolesRestored)
	}
}
