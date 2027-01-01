package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"syn/internal/domain"
)

type mockChallengeRepo struct {
	mu          sync.Mutex
	challenges  map[string]*domain.TaskingChallenge
	days        map[string]map[int]*domain.TaskingChallengeDay
	submissions map[string]*domain.TaskingChallengeSubmission
	completions map[string]*domain.TaskingChallengeCompletion
	nextSeq     int
}

func newMockChallengeRepo() *mockChallengeRepo {
	return &mockChallengeRepo{
		challenges:  make(map[string]*domain.TaskingChallenge),
		days:        make(map[string]map[int]*domain.TaskingChallengeDay),
		submissions: make(map[string]*domain.TaskingChallengeSubmission),
		completions: make(map[string]*domain.TaskingChallengeCompletion),
	}
}

func (m *mockChallengeRepo) UpsertChallenge(_ context.Context, ch *domain.TaskingChallenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.challenges {
		if existing.GuildID == ch.GuildID && existing.Slug == ch.Slug {
			ch.ID = existing.ID
			ch.GuideMessageID = existing.GuideMessageID
			ch.PostTime = existing.PostTime
			ch.Timezone = existing.Timezone
			ch.FirstPostAt = existing.FirstPostAt
			ch.StartedAt = existing.StartedAt
			ch.Status = existing.Status
			ch.WindowDays = existing.WindowDays
			ch.CatchupEnabled = existing.CatchupEnabled
			cp := *ch
			m.challenges[ch.ID] = &cp
			return nil
		}
	}
	m.nextSeq++
	ch.ID = fmt.Sprintf("ch-%d", m.nextSeq)
	cp := *ch
	m.challenges[ch.ID] = &cp
	if m.days[ch.ID] == nil {
		m.days[ch.ID] = make(map[int]*domain.TaskingChallengeDay)
	}
	return nil
}

func (m *mockChallengeRepo) GetLatestChallenge(_ context.Context, guildID string) (*domain.TaskingChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *domain.TaskingChallenge
	for _, c := range m.challenges {
		if c.GuildID == guildID {
			cp := *c
			best = &cp
		}
	}
	if best == nil {
		return nil, domain.ErrChallengeNotFound
	}
	return best, nil
}

func (m *mockChallengeRepo) GetChallengeByID(_ context.Context, id string) (*domain.TaskingChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[id]
	if !ok {
		return nil, domain.ErrChallengeNotFound
	}
	cp := *c
	return &cp, nil
}

func (m *mockChallengeRepo) UpdateChallengeSchedule(_ context.Context, id, postTime, tz string, firstPostAt, startedAt time.Time, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[id]
	if !ok {
		return domain.ErrChallengeNotFound
	}
	fp := firstPostAt
	st := startedAt
	c.PostTime = postTime
	c.Timezone = tz
	c.FirstPostAt = &fp
	c.StartedAt = &st
	c.Status = status
	return nil
}

func (m *mockChallengeRepo) UpdateChallengeStatus(_ context.Context, id, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[id]
	if !ok {
		return domain.ErrChallengeNotFound
	}
	c.Status = status
	return nil
}

func (m *mockChallengeRepo) UpdateChallengeGuideMessageID(_ context.Context, id, msgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.challenges[id]; ok {
		c.GuideMessageID = msgID
	}
	return nil
}

func (m *mockChallengeRepo) UpdateChallengeCatchup(_ context.Context, id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[id]
	if !ok {
		return domain.ErrChallengeNotFound
	}
	c.CatchupEnabled = enabled
	return nil
}

func (m *mockChallengeRepo) UpdateChallengeWindowDays(_ context.Context, id string, windowDays int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[id]
	if !ok {
		return domain.ErrChallengeNotFound
	}
	c.WindowDays = windowDays
	return nil
}

func (m *mockChallengeRepo) UpsertDay(_ context.Context, day *domain.TaskingChallengeDay) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.days[day.ChallengeID] == nil {
		m.days[day.ChallengeID] = make(map[int]*domain.TaskingChallengeDay)
	}
	cp := *day
	if existing, ok := m.days[day.ChallengeID][day.DayNumber]; ok {
		cp.PromptMessageID = existing.PromptMessageID
		cp.PostedAt = existing.PostedAt
	}
	m.days[day.ChallengeID][day.DayNumber] = &cp
	return nil
}

func (m *mockChallengeRepo) ListDays(_ context.Context, challengeID string) ([]*domain.TaskingChallengeDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var nums []int
	for n := range m.days[challengeID] {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	out := make([]*domain.TaskingChallengeDay, 0, len(nums))
	for _, n := range nums {
		cp := *m.days[challengeID][n]
		out = append(out, &cp)
	}
	return out, nil
}

func (m *mockChallengeRepo) GetDayByNumber(_ context.Context, challengeID string, dayNum int) (*domain.TaskingChallengeDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.days[challengeID][dayNum]
	if !ok {
		return nil, domain.ErrChallengeDayNotFound
	}
	cp := *d
	return &cp, nil
}

func (m *mockChallengeRepo) GetDayByCode(_ context.Context, challengeID, code string) (*domain.TaskingChallengeDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.days[challengeID] {
		if strings.EqualFold(d.Code, code) {
			cp := *d
			return &cp, nil
		}
	}
	return nil, domain.ErrChallengeDayNotFound
}

func (m *mockChallengeRepo) MarkDayPosted(_ context.Context, challengeID string, dayNum int, promptMsgID string, postedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.days[challengeID][dayNum]
	if !ok {
		return domain.ErrChallengeDayNotFound
	}
	if d.PostedAt != nil {
		return domain.ErrChallengeDayAlreadyPosted
	}
	t := postedAt
	d.PromptMessageID = promptMsgID
	d.PostedAt = &t
	return nil
}

func (m *mockChallengeRepo) ForceMarkDayPosted(_ context.Context, challengeID string, dayNum int, promptMsgID string, postedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.days[challengeID][dayNum]
	if !ok {
		return domain.ErrChallengeDayNotFound
	}
	t := postedAt
	d.PromptMessageID = promptMsgID
	d.PostedAt = &t
	return nil
}

func (m *mockChallengeRepo) CreateSubmission(_ context.Context, sub *domain.TaskingChallengeSubmission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	sub.ID = fmt.Sprintf("sub-%d", m.nextSeq)
	cp := *sub
	m.submissions[sub.ID] = &cp
	return nil
}

func (m *mockChallengeRepo) UpdateSubmissionThreadAndReview(_ context.Context, submissionID, threadID, reviewMsgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.submissions[submissionID]; ok {
		s.ThreadID = threadID
		s.ReviewMessageID = reviewMsgID
	}
	return nil
}

func (m *mockChallengeRepo) GetSubmissionByID(_ context.Context, submissionID string) (*domain.TaskingChallengeSubmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.submissions[submissionID]
	if !ok {
		return nil, domain.ErrChallengeSubmissionNotFound
	}
	cp := *s
	return &cp, nil
}

func (m *mockChallengeRepo) HasBlockingSubmission(_ context.Context, challengeID, userID string, dayNum int) (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.UserID == userID && s.DayNumber == dayNum {
			if s.Status == domain.ChallengeSubmissionApproved || s.Status == domain.ChallengeSubmissionPending {
				return true, s.Status, nil
			}
		}
	}
	return false, "", nil
}

func (m *mockChallengeRepo) ReviewSubmission(_ context.Context, subID, status, reviewerID, reason string, reviewedAt time.Time, pts int) (*domain.TaskingChallengeSubmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.submissions[subID]
	if !ok {
		return nil, domain.ErrChallengeSubmissionNotFound
	}
	if s.Status != domain.ChallengeSubmissionPending {
		cp := *s
		return &cp, domain.ErrChallengeSubmissionAlreadyReviewed
	}
	t := reviewedAt
	s.Status = status
	s.ReviewedByID = reviewerID
	s.ReviewReason = reason
	s.ReviewedAt = &t
	s.PointsAwarded = pts
	cp := *s
	return &cp, nil
}

func (m *mockChallengeRepo) ListPendingSubmissions(_ context.Context, challengeID string, limit int) ([]*domain.TaskingChallengeSubmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.TaskingChallengeSubmission
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.Status == domain.ChallengeSubmissionPending {
			cp := *s
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *mockChallengeRepo) ListUserSubmissions(_ context.Context, challengeID, userID string) ([]*domain.TaskingChallengeSubmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.TaskingChallengeSubmission
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.UserID == userID {
			cp := *s
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *mockChallengeRepo) CountUserApprovedDays(_ context.Context, challengeID, userID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[int]bool)
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.UserID == userID && s.Status == domain.ChallengeSubmissionApproved {
			seen[s.DayNumber] = true
		}
	}
	return len(seen), nil
}

func (m *mockChallengeRepo) GetLeaderboard(_ context.Context, challengeID string, limit int) ([]*domain.ChallengeLeaderboardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	byUser := make(map[string]map[int]bool)
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.Status == domain.ChallengeSubmissionApproved {
			if byUser[s.UserID] == nil {
				byUser[s.UserID] = make(map[int]bool)
			}
			byUser[s.UserID][s.DayNumber] = true
		}
	}
	var out []*domain.ChallengeLeaderboardEntry
	for uid, days := range byUser {
		_, completed := m.completions[challengeID+":"+uid]
		out = append(out, &domain.ChallengeLeaderboardEntry{
			UserID:        uid,
			CompletedDays: len(days),
			CompletedAll:  completed,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CompletedDays > out[j].CompletedDays })
	return out, nil
}

func (m *mockChallengeRepo) RecordCompletion(_ context.Context, comp *domain.TaskingChallengeCompletion) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := comp.ChallengeID + ":" + comp.UserID
	if _, exists := m.completions[key]; exists {
		return false, nil
	}
	cp := *comp
	m.completions[key] = &cp
	return true, nil
}

func (m *mockChallengeRepo) MarkCompletionRoleGranted(_ context.Context, challengeID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.completions[challengeID+":"+userID]; ok {
		c.RoleGranted = true
	}
	return nil
}

func (m *mockChallengeRepo) GetCompletion(_ context.Context, challengeID, userID string) (*domain.TaskingChallengeCompletion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.completions[challengeID+":"+userID]
	if !ok {
		return nil, nil
	}
	cp := *c
	return &cp, nil
}

type mockChallengePointsAwarder struct {
	mu      sync.Mutex
	awards  []string
	byUser  map[string]int
}

func newMockChallengePointsAwarder() *mockChallengePointsAwarder {
	return &mockChallengePointsAwarder{byUser: make(map[string]int)}
}

func (m *mockChallengePointsAwarder) AwardChallengePoints(_ context.Context, _, userID, _, activityKey string, points int, _ string) (*domain.AwardResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byUser[userID] += points
	m.awards = append(m.awards, fmt.Sprintf("%s:%s:+%d", userID, activityKey, points))
	return &domain.AwardResult{
		Member: &domain.MemberPoints{UserID: userID, Points: m.byUser[userID]},
	}, nil
}

func TestChallengeService_ScheduleWindowCatchupAndFullCompletion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := newMockChallengeRepo()
	pts := newMockChallengePointsAwarder()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	tmpDir := t.TempDir()

	// Drop Day 1 photo directly into local server folder to verify auto-discovery
	janDir := filepath.Join(tmpDir, "january")
	if err := os.MkdirAll(janDir, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(janDir, "day01.png"), []byte("fake-png-bytes"), 0o644); err != nil {
		t.Fatalf("write photo failed: %v", err)
	}

	svc := NewChallengeService(repo, pts, nil, []string{"role_staff"}, tmpDir, logger)

	// Start clock at Jan 1, 2027 11:00 AM EST (16:00 UTC)
	locEST, _ := time.LoadLocation("America/New_York")
	currentNow := time.Date(2027, 1, 1, 11, 0, 0, 0, locEST)
	svc.SetNow(func() time.Time { return currentNow })

	ch, days, err := svc.SetupChallenge(ctx, ChallengeSetupParams{
		GuildID:              "guild_1",
		Title:                "January Tasking Challenge",
		PromptsChannelID:     "ch_prompts",
		SubmissionsChannelID: "ch_subs",
		CompletionRoleID:     "role_jan_champ",
		CodePrefix:           "JAN",
		TotalDays:            31,
		ActorID:              "staff_1",
	})
	if err != nil {
		t.Fatalf("SetupChallenge failed: %v", err)
	}
	if len(days) != 31 || days[0].Code != "JAN01" || days[30].Code != "JAN31" {
		t.Fatalf("unexpected seeded days: count=%d first=%+v last=%+v", len(days), days[0], days[len(days)-1])
	}
	if lp, _ := svc.ResolveDayImage(ch, days[0]); !strings.HasSuffix(lp, "day01.png") {
		t.Fatalf("expected auto-discovered day01.png, got %q", lp)
	}

	// Start schedule at 12:00 PM EST
	_, firstPost, err := svc.StartChallenge(ctx, "guild_1", "12:00 PM", "EST", false, "staff_1")
	if err != nil {
		t.Fatalf("StartChallenge failed: %v", err)
	}
	if firstPost.Hour() != 12 || firstPost.Minute() != 0 {
		t.Fatalf("expected 12:00 EST first post, got %v", firstPost)
	}

	// At 11:00 AM EST, Day 1 is NOT due yet
	if _, dueDay, err := svc.NextDueDay(ctx, "guild_1"); err != nil || dueDay != nil {
		t.Fatalf("expected no due day at 11:00 AM, got day=%+v err=%v", dueDay, err)
	}

	// Advance clock to 12:00 PM EST -> Day 1 is due!
	currentNow = time.Date(2027, 1, 1, 12, 0, 0, 0, locEST)
	_, dueDay, err := svc.NextDueDay(ctx, "guild_1")
	if err != nil || dueDay == nil || dueDay.DayNumber != 1 {
		t.Fatalf("expected Day 1 due at 12:00 PM EST, got day=%+v err=%v", dueDay, err)
	}
	if err := svc.MarkDayPosted(ctx, ch.ID, 1, "msg_day1"); err != nil {
		t.Fatalf("MarkDayPosted Day 1 failed: %v", err)
	}
	// Marking Day 1 posted again is rejected
	if err := svc.MarkDayPosted(ctx, ch.ID, 1, "msg_dup"); !errors.Is(err, domain.ErrChallengeDayAlreadyPosted) {
		t.Fatalf("expected ErrChallengeDayAlreadyPosted, got %v", err)
	}

	// Unposted Day 2 cannot be submitted
	day2, _ := svc.GetDayByNumber(ctx, ch.ID, 2)
	if _, err := svc.CreateSubmission(ctx, ch, day2, "user_1", "ch_subs", "m1", "JAN02 done"); !errors.Is(err, domain.ErrChallengeDayNotPosted) {
		t.Fatalf("expected ErrChallengeDayNotPosted for unposted Day 2, got %v", err)
	}

	// Advance clock past the 2-day (48h) window -> Jan 3 13:00 EST (49h after Day 1 post)
	currentNow = time.Date(2027, 1, 3, 13, 0, 0, 0, locEST)
	day1, _ := svc.GetDayByNumber(ctx, ch.ID, 1)
	if _, err := svc.CreateSubmission(ctx, ch, day1, "user_1", "ch_subs", "m2", "JAN01 late!"); !errors.Is(err, domain.ErrChallengeSubmissionWindowClosed) {
		t.Fatalf("expected ErrChallengeSubmissionWindowClosed after 49h, got %v", err)
	}

	// Admin enables Catch-Up Mode -> Day 1 can now be submitted!
	ch, err = svc.SetCatchupEnabled(ctx, "guild_1", true, "admin_1")
	if err != nil {
		t.Fatalf("SetCatchupEnabled failed: %v", err)
	}
	sub1, err := svc.CreateSubmission(ctx, ch, day1, "user_1", "ch_subs", "m3", "jan01 my submission")
	if err != nil {
		t.Fatalf("expected submission to succeed with catchup enabled, got %v", err)
	}

	// Duplicate submission while pending is blocked
	if _, err := svc.CreateSubmission(ctx, ch, day1, "user_1", "ch_subs", "m4", "JAN01 again"); !errors.Is(err, domain.ErrChallengeAlreadySubmitted) {
		t.Fatalf("expected ErrChallengeAlreadySubmitted while pending, got %v", err)
	}

	// Non-staff cannot approve or deny
	if _, err := svc.ApproveSubmission(ctx, sub1.ID, "user_2", []string{"role_member"}); !errors.Is(err, domain.ErrChallengeNotStaff) {
		t.Fatalf("expected ErrChallengeNotStaff, got %v", err)
	}

	// Staff denies sub1 -> user_1 can now resubmit!
	if _, err := svc.DenySubmission(ctx, sub1.ID, "staff_1", []string{"role_staff"}, "Missing photo proof"); err != nil {
		t.Fatalf("DenySubmission failed: %v", err)
	}
	sub1Retry, err := svc.CreateSubmission(ctx, ch, day1, "user_1", "ch_subs", "m5", "JAN01 fixed with photo!")
	if err != nil {
		t.Fatalf("expected resubmission after denial to succeed, got %v", err)
	}

	// Staff approves retry -> +5 points granted
	res1, err := svc.ApproveSubmission(ctx, sub1Retry.ID, "staff_1", []string{"role_staff"})
	if err != nil {
		t.Fatalf("ApproveSubmission failed: %v", err)
	}
	if res1.DailyPoints != 5 || res1.CompletedDays != 1 || res1.JustCompletedAll {
		t.Fatalf("unexpected Day 1 approval result: %+v", res1)
	}
	// Double-approving the same submission is rejected
	if _, err := svc.ApproveSubmission(ctx, sub1Retry.ID, "staff_2", []string{"role_staff"}); !errors.Is(err, domain.ErrChallengeSubmissionAlreadyReviewed) {
		t.Fatalf("expected ErrChallengeSubmissionAlreadyReviewed on duplicate approve, got %v", err)
	}

	// Complete remaining days 2..31 and verify 31/31 completion awards +50 bonus points!
	var finalRes *domain.ChallengeReviewResult
	for d := 2; d <= 31; d++ {
		if err := svc.MarkDayPosted(ctx, ch.ID, d, fmt.Sprintf("msg_day%d", d)); err != nil {
			t.Fatalf("MarkDayPosted day %d failed: %v", d, err)
		}
		dayObj, _ := svc.GetDayByNumber(ctx, ch.ID, d)
		sub, err := svc.CreateSubmission(ctx, ch, dayObj, "user_1", "ch_subs", fmt.Sprintf("m_d%d", d), fmt.Sprintf("%s done", dayObj.Code))
		if err != nil {
			t.Fatalf("CreateSubmission day %d failed: %v", d, err)
		}
		finalRes, err = svc.ApproveSubmission(ctx, sub.ID, "staff_1", []string{"role_staff"})
		if err != nil {
			t.Fatalf("ApproveSubmission day %d failed: %v", d, err)
		}
	}

	if !finalRes.JustCompletedAll || finalRes.CompletedDays != 31 || finalRes.BonusPoints != 50 {
		t.Fatalf("expected 31/31 full completion with +50 bonus, got %+v", finalRes)
	}
	// Total points awarded: 31 * 5 + 50 = 205
	if got := pts.byUser["user_1"]; got != 205 {
		t.Fatalf("expected 205 total points (155 daily + 50 completion bonus), got %d", got)
	}
}

func TestChallengeService_NumberedTitlePhotoDiscovery(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := newMockChallengeRepo()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	tmpDir := t.TempDir()

	janDir := filepath.Join(tmpDir, "january")
	if err := os.MkdirAll(janDir, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	for _, name := range []string{
		"01_-_Behind_the_Identity.png",
		"02_-_Yes_No_Maybe.png",
		"10_-_Deep_Trust.jpg",
	} {
		if err := os.WriteFile(filepath.Join(janDir, name), []byte("img-bytes"), 0o644); err != nil {
			t.Fatalf("write %s failed: %v", name, err)
		}
	}

	svc := NewChallengeService(repo, nil, nil, []string{"role_staff"}, tmpDir, logger)
	ch, days, err := svc.SetupChallenge(ctx, ChallengeSetupParams{
		GuildID:              "guild_photos",
		Title:                "January Tasking Challenge",
		PromptsChannelID:     "forum_1",
		SubmissionsChannelID: "forum_1",
		CompletionRoleID:     "role_champ",
		CodePrefix:           "JAN",
		TotalDays:            10,
		ActorID:              "staff_1",
	})
	if err != nil {
		t.Fatalf("SetupChallenge failed: %v", err)
	}

	if got := svc.CountReadyPhotos(ch, days); got != 3 {
		t.Fatalf("expected 3 ready photos discovered, got %d", got)
	}

	if lp, _ := svc.ResolveDayImage(ch, days[0]); filepath.Base(lp) != "01_-_Behind_the_Identity.png" {
		t.Fatalf("expected Day 1 photo 01_-_Behind_the_Identity.png, got %q", lp)
	}
	if got := svc.ResolveDayTitle(ch, days[0]); got != "Behind the Identity" {
		t.Errorf("expected Day 1 title 'Behind the Identity', got %q", got)
	}

	if lp, _ := svc.ResolveDayImage(ch, days[1]); filepath.Base(lp) != "02_-_Yes_No_Maybe.png" {
		t.Fatalf("expected Day 2 photo 02_-_Yes_No_Maybe.png, got %q", lp)
	}
	if got := svc.ResolveDayTitle(ch, days[1]); got != "Yes No Maybe" {
		t.Errorf("expected Day 2 title 'Yes No Maybe', got %q", got)
	}

	if lp, _ := svc.ResolveDayImage(ch, days[9]); filepath.Base(lp) != "10_-_Deep_Trust.jpg" {
		t.Fatalf("expected Day 10 photo 10_-_Deep_Trust.jpg, got %q", lp)
	}
	if got := svc.ResolveDayTitle(ch, days[9]); got != "Deep Trust" {
		t.Errorf("expected Day 10 title 'Deep Trust', got %q", got)
	}

	// Day 3 has no photo -> must NOT accidentally match 10 or 01/02
	if lp, url := svc.ResolveDayImage(ch, days[2]); lp != "" || url != "" {
		t.Errorf("expected Day 3 to have no photo, got lp=%q url=%q", lp, url)
	}
}
