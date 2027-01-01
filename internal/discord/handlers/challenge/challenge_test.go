package challenge_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/challenge"
	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
	"syn/internal/service"
	"sync"
)

type memChallengeRepo struct {
	mu          sync.Mutex
	challenges  map[string]*domain.TaskingChallenge
	days        map[string]map[int]*domain.TaskingChallengeDay
	submissions map[string]*domain.TaskingChallengeSubmission
	completions map[string]*domain.TaskingChallengeCompletion
	seq         int
}

func newMemChallengeRepo() *memChallengeRepo {
	return &memChallengeRepo{
		challenges:  make(map[string]*domain.TaskingChallenge),
		days:        make(map[string]map[int]*domain.TaskingChallengeDay),
		submissions: make(map[string]*domain.TaskingChallengeSubmission),
		completions: make(map[string]*domain.TaskingChallengeCompletion),
	}
}

func (m *memChallengeRepo) UpsertChallenge(_ context.Context, ch *domain.TaskingChallenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	if ch.ID == "" {
		ch.ID = fmt.Sprintf("ch-%d", m.seq)
	}
	cp := *ch
	m.challenges[ch.ID] = &cp
	if m.days[ch.ID] == nil {
		m.days[ch.ID] = make(map[int]*domain.TaskingChallengeDay)
	}
	return nil
}
func (m *memChallengeRepo) GetLatestChallenge(_ context.Context, guildID string) (*domain.TaskingChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.challenges {
		if c.GuildID == guildID {
			cp := *c
			return &cp, nil
		}
	}
	return nil, domain.ErrChallengeNotFound
}
func (m *memChallengeRepo) GetChallengeByID(_ context.Context, id string) (*domain.TaskingChallenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[id]
	if !ok {
		return nil, domain.ErrChallengeNotFound
	}
	cp := *c
	return &cp, nil
}
func (m *memChallengeRepo) UpdateChallengeSchedule(_ context.Context, id, pt, tz string, fp, st time.Time, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.challenges[id]
	c.PostTime, c.Timezone, c.FirstPostAt, c.StartedAt, c.Status = pt, tz, &fp, &st, status
	return nil
}
func (m *memChallengeRepo) UpdateChallengeStatus(_ context.Context, id, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[id].Status = status
	return nil
}
func (m *memChallengeRepo) UpdateChallengeGuideMessageID(_ context.Context, id, msgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[id].GuideMessageID = msgID
	return nil
}
func (m *memChallengeRepo) UpdateChallengeCatchup(_ context.Context, id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[id].CatchupEnabled = enabled
	return nil
}
func (m *memChallengeRepo) UpdateChallengeWindowDays(_ context.Context, id string, days int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.challenges[id].WindowDays = days
	return nil
}
func (m *memChallengeRepo) UpsertDay(_ context.Context, day *domain.TaskingChallengeDay) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.days[day.ChallengeID] == nil {
		m.days[day.ChallengeID] = make(map[int]*domain.TaskingChallengeDay)
	}
	cp := *day
	m.days[day.ChallengeID][day.DayNumber] = &cp
	return nil
}
func (m *memChallengeRepo) ListDays(_ context.Context, challengeID string) ([]*domain.TaskingChallengeDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var nums []int
	for n := range m.days[challengeID] {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var out []*domain.TaskingChallengeDay
	for _, n := range nums {
		cp := *m.days[challengeID][n]
		out = append(out, &cp)
	}
	return out, nil
}
func (m *memChallengeRepo) GetDayByNumber(_ context.Context, challengeID string, dayNum int) (*domain.TaskingChallengeDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.days[challengeID][dayNum]
	if !ok {
		return nil, domain.ErrChallengeDayNotFound
	}
	cp := *d
	return &cp, nil
}
func (m *memChallengeRepo) GetDayByCode(_ context.Context, challengeID, code string) (*domain.TaskingChallengeDay, error) {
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
func (m *memChallengeRepo) MarkDayPosted(_ context.Context, challengeID string, dayNum int, msgID string, postedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.days[challengeID][dayNum]
	if d.PostedAt != nil {
		return domain.ErrChallengeDayAlreadyPosted
	}
	d.PromptMessageID = msgID
	d.PostedAt = &postedAt
	return nil
}
func (m *memChallengeRepo) ForceMarkDayPosted(_ context.Context, challengeID string, dayNum int, msgID string, postedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.days[challengeID][dayNum]
	if !ok {
		return domain.ErrChallengeDayNotFound
	}
	d.PromptMessageID = msgID
	d.PostedAt = &postedAt
	return nil
}
func (m *memChallengeRepo) CreateSubmission(_ context.Context, sub *domain.TaskingChallengeSubmission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	sub.ID = fmt.Sprintf("sub-%d", m.seq)
	cp := *sub
	m.submissions[sub.ID] = &cp
	return nil
}
func (m *memChallengeRepo) UpdateSubmissionThreadAndReview(_ context.Context, subID, threadID, reviewMsgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.submissions[subID]; ok {
		s.ThreadID = threadID
		s.ReviewMessageID = reviewMsgID
	}
	return nil
}
func (m *memChallengeRepo) GetSubmissionByID(_ context.Context, subID string) (*domain.TaskingChallengeSubmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.submissions[subID]
	if !ok {
		return nil, domain.ErrChallengeSubmissionNotFound
	}
	cp := *s
	return &cp, nil
}
func (m *memChallengeRepo) HasBlockingSubmission(_ context.Context, challengeID, userID string, dayNum int) (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.UserID == userID && s.DayNumber == dayNum &&
			(s.Status == domain.ChallengeSubmissionPending || s.Status == domain.ChallengeSubmissionApproved) {
			return true, s.Status, nil
		}
	}
	return false, "", nil
}
func (m *memChallengeRepo) ReviewSubmission(_ context.Context, subID, status, reviewerID, reason string, reviewedAt time.Time, pts int) (*domain.TaskingChallengeSubmission, error) {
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
	s.Status = status
	s.ReviewedByID = reviewerID
	s.ReviewReason = reason
	s.ReviewedAt = &reviewedAt
	s.PointsAwarded = pts
	cp := *s
	return &cp, nil
}
func (m *memChallengeRepo) ListPendingSubmissions(_ context.Context, challengeID string, _ int) ([]*domain.TaskingChallengeSubmission, error) {
	return nil, nil
}
func (m *memChallengeRepo) ListUserSubmissions(_ context.Context, challengeID, userID string) ([]*domain.TaskingChallengeSubmission, error) {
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
func (m *memChallengeRepo) CountUserApprovedDays(_ context.Context, challengeID, userID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[int]bool{}
	for _, s := range m.submissions {
		if s.ChallengeID == challengeID && s.UserID == userID && s.Status == domain.ChallengeSubmissionApproved {
			seen[s.DayNumber] = true
		}
	}
	return len(seen), nil
}
func (m *memChallengeRepo) GetLeaderboard(_ context.Context, _ string, _ int) ([]*domain.ChallengeLeaderboardEntry, error) {
	return nil, nil
}
func (m *memChallengeRepo) RecordCompletion(_ context.Context, comp *domain.TaskingChallengeCompletion) (bool, error) {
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
func (m *memChallengeRepo) MarkCompletionRoleGranted(_ context.Context, challengeID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.completions[challengeID+":"+userID]; ok {
		c.RoleGranted = true
	}
	return nil
}
func (m *memChallengeRepo) GetCompletion(_ context.Context, challengeID, userID string) (*domain.TaskingChallengeCompletion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.completions[challengeID+":"+userID], nil
}

type fakePointsAwarder struct {
	mu     sync.Mutex
	totals map[string]int
}

func (f *fakePointsAwarder) AwardChallengePoints(_ context.Context, _, userID, _, _ string, points int, _ string) (*domain.AwardResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.totals == nil {
		f.totals = make(map[string]int)
	}
	f.totals[userID] += points
	return &domain.AwardResult{Member: &domain.MemberPoints{UserID: userID, Points: f.totals[userID]}}, nil
}

func TestChallengeHandler_EndToEndSubmissionThreadAndStaffApproval(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newMemChallengeRepo()
	pts := &fakePointsAwarder{}
	tmpDir := t.TempDir()

	// Create 1-day challenge in this test so approving Day 1 immediately triggers 100% completion role + 50 bonus pts
	janDir := filepath.Join(tmpDir, "january")
	_ = os.MkdirAll(janDir, 0o755)
	_ = os.WriteFile(filepath.Join(janDir, "day01.png"), []byte("png-data"), 0o644)

	svc := service.NewChallengeService(repo, pts, nil, []string{"role_staff"}, tmpDir, logger)
	cfg := &config.Config{GuildID: "guild_1", PointsChannelID: "ch_points"}
	resCache := cache.NewResourceCache(logger)
	h := challenge.NewChallengeHandler(svc, cfg, resCache, logger)

	ch, days, err := svc.SetupChallenge(ctx, service.ChallengeSetupParams{
		GuildID:              "guild_1",
		Title:                "January Tasking Challenge",
		PromptsChannelID:     "ch_prompts",
		SubmissionsChannelID: "ch_subs",
		CompletionRoleID:     "role_jan_30",
		CodePrefix:           "JAN",
		TotalDays:            1,
		ActorID:              "staff_1",
	})
	if err != nil {
		t.Fatalf("SetupChallenge failed: %v", err)
	}

	var mu sync.Mutex
	var guidePinned bool
	var promptPostedWithPhoto bool
	var threadCreated bool
	var reviewCardPosted bool
	var reviewCardEdited bool
	var completionRoleGranted bool
	var celebrationPosted bool
	var nonStaffDenied bool

	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		bodyBytes, _ := io.ReadAll(req.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		switch {
		case req.Method == http.MethodPut && strings.Contains(path, "/channels/ch_prompts/pins/"):
			guidePinned = true
		case req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_prompts/messages"):
			if strings.Contains(bodyStr, "day01.png") && strings.Contains(bodyStr, "JAN01") {
				promptPostedWithPhoto = true
			}
		case req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_subs/messages/user_msg_1/threads"):
			threadCreated = true
		case req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_subs/messages"):
			if strings.Contains(bodyStr, "btn_challenge_approve:") && strings.Contains(bodyStr, "btn_challenge_deny:") {
				reviewCardPosted = true
			}
			if strings.Contains(bodyStr, "Completion Bonus") {
				celebrationPosted = true
			}
		case req.Method == http.MethodPatch && strings.Contains(path, "/channels/ch_subs/messages/"):
			reviewCardEdited = true
		case req.Method == http.MethodPut && strings.Contains(path, "/members/user_challenger/roles/role_jan_30"):
			completionRoleGranted = true
		case req.Method == http.MethodPost && strings.Contains(path, "/interactions/int_nonstaff/"):
			if strings.Contains(bodyStr, "Access Denied") {
				nonStaffDenied = true
			}
		}
		mu.Unlock()

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"discord_id_123"}`)),
			Header:     make(http.Header),
		}, nil
	})

	// 1. Post & pin top guide in prompts channel
	if _, err := h.PostOrUpdateGuide(ctx, s, ch); err != nil {
		t.Fatalf("PostOrUpdateGuide failed: %v", err)
	}

	// 2. Post Day 1 photo prompt with simple code JAN01
	if _, err := h.PostDayPrompt(ctx, s, ch, days[0]); err != nil {
		t.Fatalf("PostDayPrompt failed: %v", err)
	}

	// 3. Member posts message starting with JAN01 in submissions channel
	h.HandleMessageCreate(s, &discordgo.MessageCreate{
		Message: &discordgo.Message{
			ID:        "user_msg_1",
			GuildID:   "guild_1",
			ChannelID: "ch_subs",
			Content:   "jan01 Here is my completed Day 1 task!",
			Author:    &discordgo.User{ID: "user_challenger", Username: "challenger"},
		},
	})

	// Locate created submission ID
	subs, _ := repo.ListUserSubmissions(ctx, ch.ID, "user_challenger")
	if len(subs) != 1 {
		t.Fatalf("expected 1 submission created, got %d", len(subs))
	}
	subID := subs[0].ID

	// 4. Non-staff clicking Approve is rejected
	h.HandleComponentInteraction(s, &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_nonstaff",
			Token:     "tok_ns",
			GuildID:   "guild_1",
			ChannelID: "ch_subs",
			Type:      discordgo.InteractionMessageComponent,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "user_challenger"}, Roles: []string{"role_member"}},
			Data:      discordgo.MessageComponentInteractionData{CustomID: challenge.ChallengeApproveButtonPrefix + subID},
		},
	})

	// 5. Staff clicks Green Approve button -> +5 pts + 50 completion bonus + Completion Role + celebration
	h.HandleComponentInteraction(s, &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_staff_approve",
			Token:     "tok_ok",
			GuildID:   "guild_1",
			ChannelID: "ch_subs",
			Type:      discordgo.InteractionMessageComponent,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "staff_1"}, Roles: []string{"role_staff"}},
			Data:      discordgo.MessageComponentInteractionData{CustomID: challenge.ChallengeApproveButtonPrefix + subID},
		},
	})

	mu.Lock()
	defer mu.Unlock()
	if !guidePinned {
		t.Error("expected top How-to-Participate guide to be pinned in prompts channel")
	}
	if !promptPostedWithPhoto {
		t.Error("expected Day 1 prompt to be posted with local photo attachment day01.png and code JAN01")
	}
	if !threadCreated {
		t.Error("expected discussion thread to be created on user submission message")
	}
	if !reviewCardPosted {
		t.Error("expected immediate review card with Approve & Deny buttons after submission")
	}
	if !nonStaffDenied {
		t.Error("expected non-staff Approve button click to be denied")
	}
	if !reviewCardEdited {
		t.Error("expected review card to be updated & buttons disabled after Staff approval")
	}
	if !completionRoleGranted {
		t.Error("expected Completion Role to be assigned immediately upon completing all days")
	}
	if !celebrationPosted {
		t.Error("expected completion celebration embed to be posted")
	}
	if got := pts.totals["user_challenger"]; got != 55 {
		t.Errorf("expected 55 total points (5 daily + 50 completion bonus), got %d", got)
	}
}

func TestChallengeHandler_JanuaryChallangeForumWorkflow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newMemChallengeRepo()
	pts := &fakePointsAwarder{}
	tmpDir := t.TempDir()

	janDir := filepath.Join(tmpDir, "january")
	_ = os.MkdirAll(janDir, 0o755)
	_ = os.WriteFile(filepath.Join(janDir, "day01.png"), []byte("png-data"), 0o644)

	svc := service.NewChallengeService(repo, pts, nil, []string{"role_staff"}, tmpDir, logger)
	cfg := &config.Config{GuildID: "guild_forum", PointsChannelID: "ch_points"}
	resCache := cache.NewResourceCache(logger)
	h := challenge.NewChallengeHandler(svc, cfg, resCache, logger)

	var mu sync.Mutex
	var createdForumName string
	var tagsConfigured bool
	var guideForumPostCreated bool
	var guideForumPostPinned bool
	var day1ForumPostWithPhoto bool
	var pendingTagApplied bool
	var approvedTagApplied bool
	var reviewCardInForumPost bool
	var celebrationInForumPost bool
	var rawMessageToForumChannel bool
	var completionRoleGranted bool

	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		bodyBytes, _ := io.ReadAll(req.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		defer mu.Unlock()

		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/guilds/guild_forum/channels"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`[]`)),
				Header:     make(http.Header),
			}, nil

		case req.Method == http.MethodPost && strings.HasSuffix(path, "/guilds/guild_forum/channels"):
			if strings.Contains(bodyStr, `"name":"january-challange"`) && strings.Contains(bodyStr, `"type":15`) {
				createdForumName = "january-challange"
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"forum_jan_1","name":"january-challange","type":15,"available_tags":[]}`)),
				Header:     make(http.Header),
			}, nil

		case req.Method == http.MethodGet && strings.HasSuffix(path, "/channels/forum_jan_1"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"forum_jan_1","name":"january-challange","type":15,"available_tags":[]}`)),
				Header:     make(http.Header),
			}, nil

		case req.Method == http.MethodPatch && strings.HasSuffix(path, "/channels/forum_jan_1"):
			if strings.Contains(bodyStr, "Pending Review") && strings.Contains(bodyStr, "Approved") {
				tagsConfigured = true
			}
			resp := `{"id":"forum_jan_1","name":"january-challange","type":15,"available_tags":[
				{"id":"tag_guide","name":"Guide"},
				{"id":"tag_prompt","name":"Daily Prompt"},
				{"id":"tag_pending","name":"Pending Review"},
				{"id":"tag_approved","name":"Approved"},
				{"id":"tag_revise","name":"Needs Revision"}
			]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(resp)),
				Header:     make(http.Header),
			}, nil

		case req.Method == http.MethodPost && strings.HasSuffix(path, "/channels/forum_jan_1/threads"):
			if strings.Contains(bodyStr, "How to Participate") {
				guideForumPostCreated = true
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":"thread_guide_1","parent_id":"forum_jan_1","type":11}`)),
					Header:     make(http.Header),
				}, nil
			}
			if strings.Contains(bodyStr, "day01.png") && strings.Contains(bodyStr, "JAN01") {
				day1ForumPostWithPhoto = true
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":"thread_day1_1","parent_id":"forum_jan_1","type":11}`)),
					Header:     make(http.Header),
				}, nil
			}

		case req.Method == http.MethodPost && strings.HasSuffix(path, "/channels/forum_jan_1/messages"):
			rawMessageToForumChannel = true

		case req.Method == http.MethodPatch && strings.HasSuffix(path, "/channels/thread_guide_1"):
			if strings.Contains(bodyStr, `"flags":2`) {
				guideForumPostPinned = true
			}

		case req.Method == http.MethodPatch && strings.HasSuffix(path, "/channels/thread_user_sub_1"):
			if strings.Contains(bodyStr, `"tag_pending"`) {
				pendingTagApplied = true
			}
			if strings.Contains(bodyStr, `"tag_approved"`) {
				approvedTagApplied = true
			}

		case req.Method == http.MethodPost && strings.HasSuffix(path, "/channels/thread_user_sub_1/messages"):
			if strings.Contains(bodyStr, "btn_challenge_approve:") && strings.Contains(bodyStr, "btn_challenge_deny:") {
				reviewCardInForumPost = true
			}
			if strings.Contains(bodyStr, "Completion Bonus") {
				celebrationInForumPost = true
			}

		case req.Method == http.MethodPut && strings.Contains(path, "/members/user_forum_1/roles/role_jan_champ"):
			completionRoleGranted = true
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"discord_resp_1"}`)),
			Header:     make(http.Header),
		}, nil
	})

	// 1. Auto-create "january-challange" Forum channel
	forumID, _, wasCreated, err := h.EnsureChallengeForum(s, "guild_forum", "")
	if err != nil {
		t.Fatalf("EnsureChallengeForum failed: %v", err)
	}
	if !wasCreated || forumID != "forum_jan_1" {
		t.Fatalf("expected newly created forum_jan_1, got id=%q created=%v", forumID, wasCreated)
	}

	// 2. Setup 1-day challenge pointing to the Forum channel
	ch, days, err := svc.SetupChallenge(ctx, service.ChallengeSetupParams{
		GuildID:              "guild_forum",
		Title:                "January Tasking Challenge",
		PromptsChannelID:     forumID,
		SubmissionsChannelID: forumID,
		CompletionRoleID:     "role_jan_champ",
		CodePrefix:           "JAN",
		TotalDays:            1,
		ActorID:              "staff_1",
	})
	if err != nil {
		t.Fatalf("SetupChallenge failed: %v", err)
	}

	// 3. Post & pin Guide Forum Post
	if _, err := h.PostOrUpdateGuide(ctx, s, ch); err != nil {
		t.Fatalf("PostOrUpdateGuide failed: %v", err)
	}

	// 4. Post Day 1 photo as a Forum Post
	if _, err := h.PostDayPrompt(ctx, s, ch, days[0]); err != nil {
		t.Fatalf("PostDayPrompt failed: %v", err)
	}

	// 5. Member creates a Forum Post with "JAN01" in the Forum Post title (starter message has photo/notes)
	h.HandleThreadCreate(s, &discordgo.ThreadCreate{
		Channel: &discordgo.Channel{
			ID:       "thread_user_sub_1",
			GuildID:  "guild_forum",
			ParentID: forumID,
			Name:     "JAN01 My Day 1 Task Submission",
			Type:     discordgo.ChannelTypeGuildPublicThread,
		},
		NewlyCreated: true,
	})
	h.HandleMessageCreate(s, &discordgo.MessageCreate{
		Message: &discordgo.Message{
			ID:        "thread_user_sub_1",
			GuildID:   "guild_forum",
			ChannelID: "thread_user_sub_1",
			Content:   "Completed the Day 1 task!",
			Author:    &discordgo.User{ID: "user_forum_1", Username: "forumuser"},
		},
	})

	subs, _ := repo.ListUserSubmissions(ctx, ch.ID, "user_forum_1")
	if len(subs) != 1 {
		t.Fatalf("expected 1 submission from Forum Post, got %d", len(subs))
	}

	// 6. Staff approves submission inside the Forum Post
	h.HandleComponentInteraction(s, &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_approve_forum",
			Token:     "tok_approve_forum",
			GuildID:   "guild_forum",
			ChannelID: "thread_user_sub_1",
			Type:      discordgo.InteractionMessageComponent,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "staff_1"}, Roles: []string{"role_staff"}},
			Data:      discordgo.MessageComponentInteractionData{CustomID: challenge.ChallengeApproveButtonPrefix + subs[0].ID},
		},
	})

	mu.Lock()
	defer mu.Unlock()
	if createdForumName != "january-challange" {
		t.Errorf("expected january-challange Forum channel to be created, got %q", createdForumName)
	}
	if !tagsConfigured {
		t.Error("expected Forum status tags to be configured")
	}
	if !guideForumPostCreated || !guideForumPostPinned {
		t.Errorf("expected Guide Forum Post created (%v) and pinned (%v)", guideForumPostCreated, guideForumPostPinned)
	}
	if !day1ForumPostWithPhoto {
		t.Error("expected Day 1 task photo to be created as a Forum Post with day01.png and JAN01")
	}
	if !pendingTagApplied {
		t.Error("expected Pending Review tag to be applied to member submission Forum Post")
	}
	if !reviewCardInForumPost {
		t.Error("expected Staff Review Card with Approve/Deny buttons inside member's Forum Post")
	}
	if !approvedTagApplied {
		t.Error("expected Approved tag to be applied after Staff approval")
	}
	if !completionRoleGranted {
		t.Error("expected Completion Role to be assigned immediately")
	}
	if !celebrationInForumPost {
		t.Error("expected completion celebration to be posted inside the Forum Post thread")
	}
	if rawMessageToForumChannel {
		t.Error("bot must NEVER attempt to post a raw message directly to a Forum channel (type 15)")
	}
	if got := pts.totals["user_forum_1"]; got != 55 {
		t.Errorf("expected 55 points (5 daily + 50 completion bonus), got %d", got)
	}
}

func TestChallengeHandler_UtopiaAscendantChallengeZoneAndPartialPhotos(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newMemChallengeRepo()
	tmpDir := t.TempDir()

	// Only 2 of 31 photos exist initially!
	janDir := filepath.Join(tmpDir, "january")
	_ = os.MkdirAll(janDir, 0o755)
	_ = os.WriteFile(filepath.Join(janDir, "01_-_Behind_the_Identity.png"), []byte("img1"), 0o644)
	_ = os.WriteFile(filepath.Join(janDir, "02_-_Yes_No_Maybe.png"), []byte("img2"), 0o644)

	svc := service.NewChallengeService(repo, nil, nil, []string{"role_staff"}, tmpDir, logger)
	currentNow := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	svc.SetNow(func() time.Time { return currentNow })

	cfg := &config.Config{GuildID: "guild_partial"}
	resCache := cache.NewResourceCache(logger)
	h := challenge.NewChallengeHandler(svc, cfg, resCache, logger)

	var mu sync.Mutex
	var createdRoleName string
	var postedForumTitles []string

	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		bodyBytes, _ := io.ReadAll(req.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		defer mu.Unlock()

		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/guilds/guild_partial/roles"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`[]`)),
				Header:     make(http.Header),
			}, nil
		case req.Method == http.MethodPost && strings.HasSuffix(path, "/guilds/guild_partial/roles"):
			if strings.Contains(bodyStr, "Utopia Ascendant") {
				createdRoleName = "Utopia Ascendant"
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"role_utopia_ascendant","name":"Utopia Ascendant"}`)),
				Header:     make(http.Header),
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/guilds/guild_partial/channels"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`[{"id":"ch_challenge_zone","name":"💬・Challenge Zone","type":0}]`)),
				Header:     make(http.Header),
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/channels/forum_jan_partial"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"forum_jan_partial","name":"january-challange","type":15,"available_tags":[]}`)),
				Header:     make(http.Header),
			}, nil
		case req.Method == http.MethodPost && strings.HasSuffix(path, "/channels/forum_jan_partial/threads"):
			postedForumTitles = append(postedForumTitles, bodyStr)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"id":"th_%d","parent_id":"forum_jan_partial","type":11}`, len(postedForumTitles)))),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"ok"}`)),
			Header:     make(http.Header),
		}, nil
	})

	// 1. Auto-create "Utopia Ascendant" role when completion_role is omitted
	roleID, roleCreated, err := h.EnsureCompletionRole(s, "guild_partial", "")
	if err != nil {
		t.Fatalf("EnsureCompletionRole failed: %v", err)
	}
	if !roleCreated || roleID != "role_utopia_ascendant" {
		t.Fatalf("expected Utopia Ascendant role to be created, got id=%q created=%v", roleID, roleCreated)
	}

	// 1b. Discover existing "Challenge Zone" submissions channel automatically
	subsChID, subsCreated, err := h.EnsureSubmissionsChannel(s, "guild_partial", "", "forum_jan_partial", "")
	if err != nil {
		t.Fatalf("EnsureSubmissionsChannel failed: %v", err)
	}
	if subsCreated || subsChID != "ch_challenge_zone" {
		t.Fatalf("expected existing 'Challenge Zone' channel ch_challenge_zone to be matched, got id=%q created=%v", subsChID, subsCreated)
	}

	// 2. Setup 31-day challenge (using default TotalDays=31) with only 2 photos present
	ch, days, err := svc.SetupChallenge(ctx, service.ChallengeSetupParams{
		GuildID:              "guild_partial",
		PromptsChannelID:     "forum_jan_partial",
		SubmissionsChannelID: subsChID,
		CompletionRoleID:     roleID,
		ActorID:              "staff_1",
	})
	if err != nil {
		t.Fatalf("SetupChallenge with 2/31 photos failed: %v", err)
	}
	if ch.TotalDays != 31 || len(days) != 31 {
		t.Fatalf("expected default 31 challenge days, got TotalDays=%d len=%d", ch.TotalDays, len(days))
	}
	if got := svc.CountReadyPhotos(ch, days); got != 2 {
		t.Fatalf("expected 2/31 ready photos initially, got %d", got)
	}

	// 3. Start schedule at 12:00 UTC -> Day 1 posts on Jan 1, Day 2 posts on Jan 2
	if _, _, err := svc.StartChallenge(ctx, "guild_partial", "12:00", "UTC", false, "staff_1"); err != nil {
		t.Fatalf("StartChallenge failed: %v", err)
	}

	h.CheckDueDayOnce(ctx, s, "guild_partial") // Jan 1 12:00 -> posts Day 1
	currentNow = time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	h.CheckDueDayOnce(ctx, s, "guild_partial") // Jan 2 12:00 -> posts Day 2

	// 4. Jan 3 12:00 arrives BEFORE Day 3's photo has been uploaded -> scheduler must wait (NOT post empty!)
	currentNow = time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC)
	h.CheckDueDayOnce(ctx, s, "guild_partial")

	mu.Lock()
	countBeforeDay3Upload := len(postedForumTitles)
	mu.Unlock()
	if countBeforeDay3Upload != 2 {
		t.Fatalf("expected only Days 1 & 2 posted while Day 3 photo is missing, got %d posts", countBeforeDay3Upload)
	}

	// 5. Later on Jan 3, staff adds 03_-_Third_Task.png to the server folder -> next tick auto-discovers & posts Day 3!
	_ = os.WriteFile(filepath.Join(janDir, "03_-_Third_Task.png"), []byte("img3"), 0o644)
	h.CheckDueDayOnce(ctx, s, "guild_partial")

	mu.Lock()
	defer mu.Unlock()
	if createdRoleName != "Utopia Ascendant" {
		t.Errorf("expected role name 'Utopia Ascendant', got %q", createdRoleName)
	}
	if len(postedForumTitles) != 3 {
		t.Fatalf("expected Day 3 to auto-post as soon as 03_-_Third_Task.png was added, got %d posts", len(postedForumTitles))
	}
	if !strings.Contains(postedForumTitles[2], "Third Task") {
		t.Errorf("expected Day 3 post to auto-extract title 'Third Task', got %s", postedForumTitles[2])
	}
}

func TestChallengeHandler_FallbackPathDiscoveryAndRepostDay1(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newMemChallengeRepo()
	tmpDir := t.TempDir()

	// Simulate challenge configured with a wrong relative AssetsDir ("app/assets/challenges/january")
	// while the actual mounted directory is baseAssetsDir/january.
	svc := service.NewChallengeService(repo, nil, nil, []string{"role_staff"}, tmpDir, logger)
	cfg := &config.Config{GuildID: "guild_repost"}
	h := challenge.NewChallengeHandler(svc, cfg, cache.NewResourceCache(logger), logger)

	ch, days, err := svc.SetupChallenge(ctx, service.ChallengeSetupParams{
		GuildID:              "guild_repost",
		PromptsChannelID:     "forum_jan_repost",
		SubmissionsChannelID: "ch_challenge_zone",
		CompletionRoleID:     "role_utopia",
		AssetsDir:            filepath.Join(tmpDir, "wrong_app_prefix/assets/challenges/january"),
		ActorID:              "staff_1",
	})
	if err != nil {
		t.Fatalf("SetupChallenge failed: %v", err)
	}

	var mu sync.Mutex
	var deletedOldThread bool
	var repostedWithPhoto bool

	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		bodyBytes, _ := io.ReadAll(req.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		defer mu.Unlock()

		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(path, "/channels/forum_jan_repost"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"forum_jan_repost","name":"january-challange","type":15,"available_tags":[]}`)),
				Header:     make(http.Header),
			}, nil
		case req.Method == http.MethodDelete && strings.HasSuffix(path, "/channels/old_broken_day1_thread"):
			deletedOldThread = true
		case req.Method == http.MethodPost && strings.HasSuffix(path, "/channels/forum_jan_repost/threads"):
			if strings.Contains(bodyStr, "01_-_Behind_the_Identity.png") && strings.Contains(bodyStr, "Behind the Identity") {
				repostedWithPhoto = true
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"new_day1_thread","parent_id":"forum_jan_repost","type":11}`)),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"ok"}`)),
			Header:     make(http.Header),
		}, nil
	})

	// 1. Attempting to post Day 1 while photo is missing returns ErrChallengeDayPhotoMissing (never posts blank!)
	if _, err := h.PostDayPrompt(ctx, s, ch, days[0]); err == nil {
		t.Fatal("expected ErrChallengeDayPhotoMissing when Day 1 photo does not exist yet")
	}

	// 2. Simulate an existing broken Day 1 post in DB ("old_broken_day1_thread")
	_ = svc.ForceMarkDayPosted(ctx, ch.ID, 1, "old_broken_day1_thread")
	day1, _ := svc.GetDayByNumber(ctx, ch.ID, 1)

	// Repost while photo is STILL missing must NOT delete old_broken_day1_thread!
	if _, err := h.RepostDayPrompt(ctx, s, ch, day1, true); err == nil {
		t.Fatal("expected RepostDayPrompt to fail safely while photo is missing")
	}
	if deletedOldThread {
		t.Fatal("must not delete previous thread before confirming replacement photo exists")
	}

	// 3. Place 01_-_Behind_the_Identity.png into baseAssetsDir/january (fallback candidate dir!)
	realJanDir := filepath.Join(tmpDir, "january")
	_ = os.MkdirAll(realJanDir, 0o755)
	_ = os.WriteFile(filepath.Join(realJanDir, "01_-_Behind_the_Identity.png"), []byte("png-bytes"), 0o644)

	// 4. Run RepostDayPrompt -> discovers photo via fallback dir, deletes old_broken_day1_thread, posts new Day 1 with photo & title!
	newThreadID, err := h.RepostDayPrompt(ctx, s, ch, day1, true)
	if err != nil {
		t.Fatalf("RepostDayPrompt failed: %v", err)
	}
	if newThreadID != "new_day1_thread" {
		t.Fatalf("expected new_day1_thread, got %q", newThreadID)
	}
	if !deletedOldThread {
		t.Error("expected old broken Day 1 forum post to be deleted on repost")
	}
	if !repostedWithPhoto {
		t.Error("expected reposted Day 1 forum post to contain 01_-_Behind_the_Identity.png and title 'Behind the Identity'")
	}
}
