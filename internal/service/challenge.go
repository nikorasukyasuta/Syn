package service

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"syn/internal/domain"
)

// ChallengePointsAwarder abstracts PointsService for awarding challenge points and completion bonuses.
type ChallengePointsAwarder interface {
	AwardChallengePoints(ctx context.Context, guildID, userID, actorID, activityKey string, points int, reason string) (*domain.AwardResult, error)
}

// ChallengeSetupParams captures configuration inputs for /challenge-staff setup.
type ChallengeSetupParams struct {
	GuildID              string
	Slug                 string
	Title                string
	PromptsChannelID     string
	SubmissionsChannelID string
	CompletionRoleID     string
	CodePrefix           string
	AssetsDir            string
	TotalDays            int
	ActorID              string
}

// ChallengeService manages Monthly Tasking Challenges (e.g. January 30-Day Tasking Challenge),
// daily prompt scheduling, submission validation, staff Approve/Deny review, and 30/30 completion rewards.
type ChallengeService struct {
	repo            domain.TaskingChallengeRepository
	pointsAwarder   ChallengePointsAwarder
	auditRepo       domain.AuditRepository
	staffRoleIDs    map[string]struct{}
	baseAssetsDir   string
	logger          *slog.Logger
	mu              sync.RWMutex
	now             func() time.Time
	activeByGuild   map[string]*domain.TaskingChallenge
}

// NewChallengeService constructs a new ChallengeService.
func NewChallengeService(
	repo domain.TaskingChallengeRepository,
	pointsAwarder ChallengePointsAwarder,
	auditRepo domain.AuditRepository,
	staffRoleIDs []string,
	baseAssetsDir string,
	logger *slog.Logger,
) *ChallengeService {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.TrimSpace(baseAssetsDir) == "" {
		baseAssetsDir = "assets/challenges"
	}
	roleMap := make(map[string]struct{}, len(staffRoleIDs))
	for _, id := range staffRoleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			roleMap[trimmed] = struct{}{}
		}
	}
	return &ChallengeService{
		repo:          repo,
		pointsAwarder: pointsAwarder,
		auditRepo:     auditRepo,
		staffRoleIDs:  roleMap,
		baseAssetsDir: baseAssetsDir,
		logger:        logger,
		now:           time.Now,
		activeByGuild: make(map[string]*domain.TaskingChallenge),
	}
}

// SetNow overrides the clock function (used in unit tests).
func (s *ChallengeService) SetNow(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = fn
}

func (s *ChallengeService) nowUTC() time.Time {
	s.mu.RLock()
	fn := s.now
	s.mu.RUnlock()
	return fn().UTC()
}

// IsStaff returns true if the user holds any configured server staff role.
func (s *ChallengeService) IsStaff(roleIDs []string) bool {
	for _, r := range roleIDs {
		if _, ok := s.staffRoleIDs[r]; ok {
			return true
		}
	}
	return false
}

// Init warm-loads the latest guild challenge into memory.
func (s *ChallengeService) Init(ctx context.Context, guildID string) error {
	if s.repo == nil || strings.TrimSpace(guildID) == "" {
		return nil
	}
	ch, err := s.repo.GetLatestChallenge(ctx, guildID)
	if err != nil {
		if err == domain.ErrChallengeNotFound {
			return nil
		}
		return err
	}
	s.cacheChallenge(ch)
	return nil
}

// SetupChallenge creates or updates a guild's Monthly Tasking Challenge and seeds all daily codes/photos.
func (s *ChallengeService) SetupChallenge(ctx context.Context, params ChallengeSetupParams) (*domain.TaskingChallenge, []*domain.TaskingChallengeDay, error) {
	if s.repo == nil {
		return nil, nil, domain.ErrChallengeNotFound
	}
	if strings.TrimSpace(params.GuildID) == "" ||
		strings.TrimSpace(params.PromptsChannelID) == "" ||
		strings.TrimSpace(params.SubmissionsChannelID) == "" {
		return nil, nil, fmt.Errorf("guild, prompts channel, and submissions channel are required")
	}

	title := strings.TrimSpace(params.Title)
	if title == "" {
		title = domain.DefaultChallengeTitle
	}
	slug := domain.NormalizeChallengeSlug(params.Slug)
	if strings.TrimSpace(params.Slug) == "" {
		slug = domain.NormalizeChallengeSlug(title)
		if slug == "january-tasking-challenge" {
			slug = domain.DefaultChallengeSlug
		}
	}
	totalDays := params.TotalDays
	if totalDays <= 0 || totalDays > 60 {
		totalDays = domain.DefaultChallengeTotalDays
	}
	codePrefix := strings.ToUpper(strings.TrimSpace(params.CodePrefix))
	if codePrefix == "" {
		codePrefix = domain.DefaultChallengeCodePrefix
	}
	assetsDir := normalizeChallengeAssetsDir(params.AssetsDir)
	if assetsDir == "" {
		assetsDir = normalizeChallengeAssetsDir(filepath.Join(s.baseAssetsDir, slug))
	}
	// Ensure the server photo directory exists so staff can drop day01..day31 images directly into it.
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		s.logger.Warn("could not pre-create challenge assets directory", "dir", assetsDir, "error", err)
	}

	ch := &domain.TaskingChallenge{
		GuildID:               params.GuildID,
		Slug:                  slug,
		Title:                 title,
		TotalDays:             totalDays,
		PromptsChannelID:      strings.TrimSpace(params.PromptsChannelID),
		SubmissionsChannelID:  strings.TrimSpace(params.SubmissionsChannelID),
		CompletionRoleID:      strings.TrimSpace(params.CompletionRoleID),
		AssetsDir:             assetsDir,
		CodePrefix:            codePrefix,
		Status:                domain.ChallengeStatusDraft,
		WindowDays:            domain.DefaultChallengeWindowDays,
		CatchupEnabled:        false,
		DailyPoints:           domain.DefaultChallengeDailyPoints,
		CompletionBonusPoints: domain.DefaultChallengeCompletionBonus,
		Timezone:              "UTC",
	}

	if err := s.repo.UpsertChallenge(ctx, ch); err != nil {
		return nil, nil, err
	}

	existingDays, _ := s.repo.ListDays(ctx, ch.ID)
	existingMap := make(map[int]*domain.TaskingChallengeDay, len(existingDays))
	for _, d := range existingDays {
		existingMap[d.DayNumber] = d
	}

	for dayNum := 1; dayNum <= ch.TotalDays; dayNum++ {
		discoveredPath, discoveredTitle := s.discoverDayPhotoAcrossDirs(ch, dayNum)
		defaultTitle := fmt.Sprintf("Day %d Task", dayNum)

		if existing, ok := existingMap[dayNum]; ok {
			changed := false
			// Auto-attach a server disk photo if one was dropped into assetsDir and not yet linked
			if existing.ImagePath == "" && discoveredPath != "" {
				existing.ImagePath = discoveredPath
				changed = true
			}
			// Auto-fill title from filename (e.g. 01_-_Behind_the_Identity.png -> "Behind the Identity")
			if discoveredTitle != "" && (strings.TrimSpace(existing.Title) == "" || strings.EqualFold(strings.TrimSpace(existing.Title), defaultTitle)) {
				existing.Title = discoveredTitle
				changed = true
			}
			if changed {
				_ = s.repo.UpsertDay(ctx, existing)
			}
			continue
		}
		dayTitle := defaultTitle
		if discoveredTitle != "" {
			dayTitle = discoveredTitle
		}
		day := &domain.TaskingChallengeDay{
			ChallengeID: ch.ID,
			DayNumber:   dayNum,
			Code:        domain.DefaultChallengeDayCode(ch.CodePrefix, dayNum),
			Title:       dayTitle,
			ImagePath:   discoveredPath,
		}
		if err := s.repo.UpsertDay(ctx, day); err != nil {
			return nil, nil, err
		}
	}

	days, err := s.repo.ListDays(ctx, ch.ID)
	if err != nil {
		return nil, nil, err
	}

	s.cacheChallenge(ch)
	s.logAudit(ctx, params.ActorID, ch.ID, fmt.Sprintf("CHALLENGE_SETUP:%s (%d days)", ch.Slug, ch.TotalDays))
	return ch, days, nil
}

// GetChallenge returns the latest configured challenge for a guild.
func (s *ChallengeService) GetChallenge(ctx context.Context, guildID string) (*domain.TaskingChallenge, error) {
	if s.repo == nil {
		return nil, domain.ErrChallengeNotFound
	}
	ch, err := s.repo.GetLatestChallenge(ctx, guildID)
	if err != nil {
		return nil, err
	}
	s.cacheChallenge(ch)
	return ch, nil
}

// CachedSubmissionsChannelID returns the cached submissions channel ID for fast message filtering.
func (s *ChallengeService) CachedSubmissionsChannelID(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ch := s.activeByGuild[guildID]; ch != nil {
		return ch.SubmissionsChannelID
	}
	return ""
}

// ListDays returns all configured days (1..N) for a challenge.
func (s *ChallengeService) ListDays(ctx context.Context, challengeID string) ([]*domain.TaskingChallengeDay, error) {
	if s.repo == nil {
		return nil, domain.ErrChallengeNotFound
	}
	return s.repo.ListDays(ctx, challengeID)
}

// GetDayByNumber returns a specific day record.
func (s *ChallengeService) GetDayByNumber(ctx context.Context, challengeID string, dayNum int) (*domain.TaskingChallengeDay, error) {
	if s.repo == nil {
		return nil, domain.ErrChallengeNotFound
	}
	return s.repo.GetDayByNumber(ctx, challengeID, dayNum)
}

// SetGuideMessageID persists the ID of the pinned guide embed at the top of the daily prompts channel.
func (s *ChallengeService) SetGuideMessageID(ctx context.Context, challengeID, messageID string) error {
	if s.repo == nil {
		return domain.ErrChallengeNotFound
	}
	if err := s.repo.UpdateChallengeGuideMessageID(ctx, challengeID, messageID); err != nil {
		return err
	}
	s.mu.Lock()
	for _, ch := range s.activeByGuild {
		if ch.ID == challengeID {
			ch.GuideMessageID = messageID
		}
	}
	s.mu.Unlock()
	return nil
}

// SetCatchupEnabled toggles Admin-only catch-up mode allowing submissions for any previously unlocked day.
func (s *ChallengeService) SetCatchupEnabled(ctx context.Context, guildID string, enabled bool, actorID string) (*domain.TaskingChallenge, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if err := s.repo.UpdateChallengeCatchup(ctx, ch.ID, enabled); err != nil {
		return nil, err
	}
	ch.CatchupEnabled = enabled
	s.cacheChallenge(ch)
	s.logAudit(ctx, actorID, ch.ID, fmt.Sprintf("CHALLENGE_CATCHUP_SET:%t", enabled))
	return ch, nil
}

// SetWindowDays updates the default submission window length (in days, default 2).
func (s *ChallengeService) SetWindowDays(ctx context.Context, guildID string, days int, actorID string) (*domain.TaskingChallenge, error) {
	if days < 1 || days > 60 {
		return nil, fmt.Errorf("submission window must be between 1 and 60 days")
	}
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if err := s.repo.UpdateChallengeWindowDays(ctx, ch.ID, days); err != nil {
		return nil, err
	}
	ch.WindowDays = days
	s.cacheChallenge(ch)
	s.logAudit(ctx, actorID, ch.ID, fmt.Sprintf("CHALLENGE_WINDOW_DAYS_SET:%d", days))
	return ch, nil
}

// SetStatus pauses or resumes a challenge.
func (s *ChallengeService) SetStatus(ctx context.Context, guildID, status, actorID string) (*domain.TaskingChallenge, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, err
	}
	if err := s.repo.UpdateChallengeStatus(ctx, ch.ID, status); err != nil {
		return nil, err
	}
	ch.Status = status
	s.cacheChallenge(ch)
	s.logAudit(ctx, actorID, ch.ID, fmt.Sprintf("CHALLENGE_STATUS_SET:%s", status))
	return ch, nil
}

// SetDayConfig updates a day's title, description, simple code, and/or photo path/URL.
func (s *ChallengeService) SetDayConfig(
	ctx context.Context,
	guildID string,
	dayNum int,
	title, description, code, imagePath, imageURL, actorID string,
) (*domain.TaskingChallenge, *domain.TaskingChallengeDay, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, nil, err
	}
	if dayNum < 1 || dayNum > ch.TotalDays {
		return nil, nil, fmt.Errorf("%w: day must be between 1 and %d", domain.ErrChallengeDayNotFound, ch.TotalDays)
	}

	day, err := s.repo.GetDayByNumber(ctx, ch.ID, dayNum)
	if err != nil {
		if err != domain.ErrChallengeDayNotFound {
			return nil, nil, err
		}
		day = &domain.TaskingChallengeDay{
			ChallengeID: ch.ID,
			DayNumber:   dayNum,
			Code:        domain.DefaultChallengeDayCode(ch.CodePrefix, dayNum),
			Title:       fmt.Sprintf("Day %d Task", dayNum),
		}
	}

	if trimmed := strings.TrimSpace(title); trimmed != "" {
		day.Title = trimmed
	}
	if trimmed := strings.TrimSpace(description); trimmed != "" {
		day.Description = trimmed
	}
	if normCode := domain.NormalizeChallengeCode(code); normCode != "" {
		day.Code = normCode
	}
	if trimmed := strings.TrimSpace(imagePath); trimmed != "" {
		day.ImagePath = trimmed
	}
	if trimmed := strings.TrimSpace(imageURL); trimmed != "" {
		day.ImageURL = trimmed
	}

	if err := s.repo.UpsertDay(ctx, day); err != nil {
		return nil, nil, err
	}
	s.logAudit(ctx, actorID, ch.ID, fmt.Sprintf("CHALLENGE_SET_DAY:%d (code=%s)", dayNum, day.Code))
	return ch, day, nil
}

// SaveDayPhotoBytes writes an image uploaded via Discord straight into the challenge's local server folder
// (e.g. assets/challenges/january/day01.png) and returns the saved file path.
func (s *ChallengeService) SaveDayPhotoBytes(ch *domain.TaskingChallenge, dayNum int, origFilename string, data []byte) (string, error) {
	if ch == nil || len(data) == 0 {
		return "", fmt.Errorf("empty photo data")
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(origFilename)))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
	default:
		ext = ".png"
	}

	dir := normalizeChallengeAssetsDir(ch.AssetsDir)
	if dir == "" {
		dir = normalizeChallengeAssetsDir(filepath.Join(s.baseAssetsDir, ch.Slug))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating challenge assets dir %s: %w", dir, err)
	}

	// Remove any older extension variant (e.g. day01.jpg when replacing with day01.png)
	for _, oldExt := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp"} {
		oldPath := filepath.Join(dir, fmt.Sprintf("day%02d%s", dayNum, oldExt))
		if oldExt != ext {
			_ = os.Remove(oldPath)
		}
	}

	destPath := filepath.Join(dir, fmt.Sprintf("day%02d%s", dayNum, ext))
	if err := os.WriteFile(destPath, data, 0o644); err != nil {
		return "", fmt.Errorf("writing challenge photo %s: %w", destPath, err)
	}
	return destPath, nil
}

// ResolveDayImage finds a day's image on disk (explicit path or auto-discovered across candidate
// challenge directories) or returns its fallback Discord URL.
func (s *ChallengeService) ResolveDayImage(ch *domain.TaskingChallenge, day *domain.TaskingChallengeDay) (localPath string, imageURL string) {
	if day == nil {
		return "", ""
	}
	if p := strings.TrimSpace(day.ImagePath); p != "" {
		for _, cand := range expandCandidateFilePaths(p) {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, ""
			}
		}
	}
	if ch != nil {
		if discovered, _ := s.discoverDayPhotoAcrossDirs(ch, day.DayNumber); discovered != "" {
			return discovered, ""
		}
	}
	return "", strings.TrimSpace(day.ImageURL)
}

// ResolveDayTitle returns the day's display title, falling back to a human-readable title
// parsed from its photo filename (e.g. "01_-_Behind_the_Identity.png" -> "Behind the Identity")
// if no custom title was explicitly configured.
func (s *ChallengeService) ResolveDayTitle(ch *domain.TaskingChallenge, day *domain.TaskingChallengeDay) string {
	if day == nil {
		return ""
	}
	defaultTitle := fmt.Sprintf("Day %d Task", day.DayNumber)
	trimmed := strings.TrimSpace(day.Title)
	if trimmed != "" && !strings.EqualFold(trimmed, defaultTitle) {
		return trimmed
	}
	if localPath, _ := s.ResolveDayImage(ch, day); localPath != "" {
		if _, parsedTitle, ok := ParseChallengePhotoFilename(filepath.Base(localPath)); ok && parsedTitle != "" {
			return parsedTitle
		}
	}
	if trimmed != "" {
		return trimmed
	}
	return defaultTitle
}

// CountReadyPhotos counts how many days currently have an available photo (disk file or URL).
func (s *ChallengeService) CountReadyPhotos(ch *domain.TaskingChallenge, days []*domain.TaskingChallengeDay) int {
	ready := 0
	for _, d := range days {
		lp, url := s.ResolveDayImage(ch, d)
		if lp != "" || url != "" {
			ready++
		}
	}
	return ready
}

// SyncDiscoveredPhotos re-scans the challenge's server folder on disk so photos added later
// in the month (e.g. starting with 2 of 30 photos and adding Days 3..30 later) have their
// paths and parsed filename titles persisted automatically without re-running setup.
func (s *ChallengeService) SyncDiscoveredPhotos(ctx context.Context, guildID string) (*domain.TaskingChallenge, []*domain.TaskingChallengeDay, int, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, nil, 0, err
	}
	days, err := s.repo.ListDays(ctx, ch.ID)
	if err != nil {
		return nil, nil, 0, err
	}

	newlyLinked := 0
	for _, d := range days {
		discoveredPath, discoveredTitle := s.discoverDayPhotoAcrossDirs(ch, d.DayNumber)
		if discoveredPath == "" {
			continue
		}
		defaultTitle := fmt.Sprintf("Day %d Task", d.DayNumber)
		changed := false
		if d.ImagePath != discoveredPath {
			// Only auto-update ImagePath if previous ImagePath is blank or no longer exists on disk
			if strings.TrimSpace(d.ImagePath) == "" {
				d.ImagePath = discoveredPath
				changed = true
			} else if _, statErr := os.Stat(d.ImagePath); statErr != nil {
				d.ImagePath = discoveredPath
				changed = true
			}
		}
		if discoveredTitle != "" && (strings.TrimSpace(d.Title) == "" || strings.EqualFold(strings.TrimSpace(d.Title), defaultTitle)) {
			d.Title = discoveredTitle
			changed = true
		}
		if changed {
			if uErr := s.repo.UpsertDay(ctx, d); uErr == nil {
				newlyLinked++
			}
		}
	}
	return ch, days, newlyLinked, nil
}

// MatchSubmission checks whether a message in channelID starts with a valid challenge day code.
// Returns (nil, nil, nil) if the channel isn't the challenge submissions channel or doesn't start with a code.
func (s *ChallengeService) MatchSubmission(
	ctx context.Context,
	guildID, channelID, rawContent string,
) (*domain.TaskingChallenge, *domain.TaskingChallengeDay, error) {
	if s.repo == nil || strings.TrimSpace(guildID) == "" || strings.TrimSpace(channelID) == "" {
		return nil, nil, nil
	}

	token := domain.ExtractLeadingCodeToken(rawContent)
	if token == "" {
		return nil, nil, nil
	}

	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		if err == domain.ErrChallengeNotFound {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if ch.SubmissionsChannelID != channelID {
		return nil, nil, nil
	}

	day, err := s.repo.GetDayByCode(ctx, ch.ID, token)
	if err != nil {
		if err == domain.ErrChallengeDayNotFound {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	return ch, day, nil
}

// CreateSubmission validates unlock status, 2-day rolling window (unless Admin catch-up is enabled),
// and duplicate prevention before persisting a new pending submission.
func (s *ChallengeService) CreateSubmission(
	ctx context.Context,
	ch *domain.TaskingChallenge,
	day *domain.TaskingChallengeDay,
	userID, channelID, messageID, rawContent string,
) (*domain.TaskingChallengeSubmission, error) {
	if ch == nil || day == nil {
		return nil, domain.ErrChallengeNotFound
	}
	if day.PostedAt == nil || day.PostedAt.IsZero() {
		return nil, domain.ErrChallengeDayNotPosted
	}

	now := s.nowUTC()
	if !ch.CatchupEnabled {
		windowDays := ch.WindowDays
		if windowDays < 1 {
			windowDays = domain.DefaultChallengeWindowDays
		}
		deadline := day.PostedAt.UTC().Add(time.Duration(windowDays) * 24 * time.Hour)
		if now.After(deadline) {
			return nil, domain.ErrChallengeSubmissionWindowClosed
		}
	}

	blocked, existingStatus, err := s.repo.HasBlockingSubmission(ctx, ch.ID, userID, day.DayNumber)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, fmt.Errorf("%w (%s)", domain.ErrChallengeAlreadySubmitted, existingStatus)
	}

	snippet := strings.TrimSpace(rawContent)
	if runes := []rune(snippet); len(runes) > domain.MaxChallengeSubmissionSnippetLength {
		snippet = string(runes[:domain.MaxChallengeSubmissionSnippetLength-3]) + "..."
	}

	sub := &domain.TaskingChallengeSubmission{
		ChallengeID:         ch.ID,
		GuildID:             ch.GuildID,
		DayNumber:           day.DayNumber,
		Code:                day.Code,
		UserID:              userID,
		SubmissionChannelID: channelID,
		SubmissionMessageID: messageID,
		ContentSnippet:      snippet,
		Status:              domain.ChallengeSubmissionPending,
		CreatedAt:           now,
	}
	if err := s.repo.CreateSubmission(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// UpdateSubmissionThreadAndReview stores the created discussion thread ID and review card message ID.
func (s *ChallengeService) UpdateSubmissionThreadAndReview(ctx context.Context, submissionID, threadID, reviewMessageID string) error {
	if s.repo == nil {
		return nil
	}
	return s.repo.UpdateSubmissionThreadAndReview(ctx, submissionID, threadID, reviewMessageID)
}

// GetSubmission retrieves a submission by ID.
func (s *ChallengeService) GetSubmission(ctx context.Context, submissionID string) (*domain.TaskingChallengeSubmission, error) {
	if s.repo == nil {
		return nil, domain.ErrChallengeSubmissionNotFound
	}
	return s.repo.GetSubmissionByID(ctx, strings.TrimSpace(submissionID))
}

// ApproveSubmission validates Staff RBAC, atomically approves the submission (preventing double-click),
// awards +5 points, marks the day complete, and awards the +50 full-completion bonus upon reaching 30/30.
func (s *ChallengeService) ApproveSubmission(
	ctx context.Context,
	submissionID, staffID string,
	staffRoles []string,
) (*domain.ChallengeReviewResult, error) {
	if staffID == "" || !s.IsStaff(staffRoles) {
		return nil, domain.ErrChallengeNotStaff
	}
	if s.repo == nil {
		return nil, domain.ErrChallengeSubmissionNotFound
	}

	existing, err := s.repo.GetSubmissionByID(ctx, strings.TrimSpace(submissionID))
	if err != nil {
		return nil, err
	}
	ch, err := s.repo.GetChallengeByID(ctx, existing.ChallengeID)
	if err != nil {
		return nil, err
	}

	dailyPts := ch.DailyPoints
	if dailyPts <= 0 {
		dailyPts = domain.DefaultChallengeDailyPoints
	}

	now := s.nowUTC()
	reviewed, err := s.repo.ReviewSubmission(
		ctx,
		existing.ID,
		domain.ChallengeSubmissionApproved,
		staffID,
		"Approved by Staff",
		now,
		dailyPts,
	)
	if err != nil {
		return nil, err
	}

	return s.finalizeApprovalRewards(ctx, ch, reviewed, staffID, dailyPts)
}

// DenySubmission validates Staff RBAC and atomically denies a pending submission so the member may resubmit.
func (s *ChallengeService) DenySubmission(
	ctx context.Context,
	submissionID, staffID string,
	staffRoles []string,
	rawReason string,
) (*domain.ChallengeReviewResult, error) {
	if staffID == "" || !s.IsStaff(staffRoles) {
		return nil, domain.ErrChallengeNotStaff
	}
	if s.repo == nil {
		return nil, domain.ErrChallengeSubmissionNotFound
	}

	reason := strings.TrimSpace(rawReason)
	if reason == "" {
		reason = domain.DefaultChallengeDenialReason
	}
	if runes := []rune(reason); len(runes) > 300 {
		reason = string(runes[:300])
	}

	existing, err := s.repo.GetSubmissionByID(ctx, strings.TrimSpace(submissionID))
	if err != nil {
		return nil, err
	}
	ch, err := s.repo.GetChallengeByID(ctx, existing.ChallengeID)
	if err != nil {
		return nil, err
	}

	reviewed, err := s.repo.ReviewSubmission(
		ctx,
		existing.ID,
		domain.ChallengeSubmissionDenied,
		staffID,
		reason,
		s.nowUTC(),
		0,
	)
	if err != nil {
		return nil, err
	}

	completedDays, _ := s.repo.CountUserApprovedDays(ctx, ch.ID, reviewed.UserID)
	s.logAudit(ctx, staffID, reviewed.UserID, fmt.Sprintf("CHALLENGE_SUBMISSION_DENIED:day=%d reason=%q", reviewed.DayNumber, reason))

	return &domain.ChallengeReviewResult{
		Challenge:     ch,
		Submission:    reviewed,
		CompletedDays: completedDays,
		TotalDays:     ch.TotalDays,
	}, nil
}

// ManualGrantDay lets Staff manually mark a day complete for a member (+5 pts and 30/30 check).
func (s *ChallengeService) ManualGrantDay(
	ctx context.Context,
	guildID, userID string,
	dayNum int,
	staffID string,
	staffRoles []string,
	note string,
) (*domain.ChallengeReviewResult, error) {
	if staffID == "" || !s.IsStaff(staffRoles) {
		return nil, domain.ErrChallengeNotStaff
	}
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, err
	}
	day, err := s.repo.GetDayByNumber(ctx, ch.ID, dayNum)
	if err != nil {
		return nil, err
	}

	blocked, status, err := s.repo.HasBlockingSubmission(ctx, ch.ID, userID, dayNum)
	if err != nil {
		return nil, err
	}
	if blocked && status == domain.ChallengeSubmissionApproved {
		return nil, fmt.Errorf("%w (already approved)", domain.ErrChallengeAlreadySubmitted)
	}

	now := s.nowUTC()
	reason := strings.TrimSpace(note)
	if reason == "" {
		reason = "Manually credited by Staff"
	}

	sub := &domain.TaskingChallengeSubmission{
		ChallengeID:         ch.ID,
		GuildID:             ch.GuildID,
		DayNumber:           day.DayNumber,
		Code:                day.Code,
		UserID:              userID,
		SubmissionChannelID: ch.SubmissionsChannelID,
		SubmissionMessageID: "manual",
		ContentSnippet:      reason,
		Status:              domain.ChallengeSubmissionPending,
		CreatedAt:           now,
	}
	if err := s.repo.CreateSubmission(ctx, sub); err != nil {
		return nil, err
	}

	dailyPts := ch.DailyPoints
	if dailyPts <= 0 {
		dailyPts = domain.DefaultChallengeDailyPoints
	}
	reviewed, err := s.repo.ReviewSubmission(ctx, sub.ID, domain.ChallengeSubmissionApproved, staffID, reason, now, dailyPts)
	if err != nil {
		return nil, err
	}
	return s.finalizeApprovalRewards(ctx, ch, reviewed, staffID, dailyPts)
}

func (s *ChallengeService) finalizeApprovalRewards(
	ctx context.Context,
	ch *domain.TaskingChallenge,
	reviewed *domain.TaskingChallengeSubmission,
	staffID string,
	dailyPts int,
) (*domain.ChallengeReviewResult, error) {
	var ptsRes *domain.AwardResult
	if s.pointsAwarder != nil {
		res, pErr := s.pointsAwarder.AwardChallengePoints(
			ctx,
			ch.GuildID,
			reviewed.UserID,
			staffID,
			domain.ActivityTaskingChallengeDaily,
			dailyPts,
			fmt.Sprintf("%s — Day %d (%s) approved", ch.Title, reviewed.DayNumber, reviewed.Code),
		)
		if pErr != nil {
			s.logger.Error("failed to award daily tasking challenge points", "error", pErr, "user_id", reviewed.UserID, "day", reviewed.DayNumber)
		} else {
			ptsRes = res
		}
	}

	completedDays, err := s.repo.CountUserApprovedDays(ctx, ch.ID, reviewed.UserID)
	if err != nil {
		return nil, err
	}

	justCompletedAll := false
	bonusPts := 0
	if completedDays >= ch.TotalDays {
		bonus := ch.CompletionBonusPoints
		if bonus <= 0 {
			bonus = domain.DefaultChallengeCompletionBonus
		}
		inserted, cErr := s.repo.RecordCompletion(ctx, &domain.TaskingChallengeCompletion{
			ChallengeID:        ch.ID,
			GuildID:            ch.GuildID,
			UserID:             reviewed.UserID,
			CompletedAt:        s.nowUTC(),
			BonusPointsAwarded: bonus,
			RoleGranted:        false,
		})
		if cErr != nil {
			s.logger.Error("failed to record challenge completion", "error", cErr, "user_id", reviewed.UserID)
		} else if inserted {
			justCompletedAll = true
			bonusPts = bonus
			if s.pointsAwarder != nil {
				bRes, bErr := s.pointsAwarder.AwardChallengePoints(
					ctx,
					ch.GuildID,
					reviewed.UserID,
					staffID,
					domain.ActivityTaskingChallengeCompletion,
					bonus,
					fmt.Sprintf("%s — Full %d-Day Completion Bonus!", ch.Title, ch.TotalDays),
				)
				if bErr != nil {
					s.logger.Error("failed to award challenge completion bonus points", "error", bErr, "user_id", reviewed.UserID)
				} else {
					ptsRes = bRes
				}
			}
			s.logAudit(ctx, staffID, reviewed.UserID, fmt.Sprintf("CHALLENGE_COMPLETED_ALL:%s (+%d bonus pts)", ch.Slug, bonus))
		}
	}

	s.logAudit(ctx, staffID, reviewed.UserID, fmt.Sprintf("CHALLENGE_SUBMISSION_APPROVED:day=%d (+%d pts, %d/%d)", reviewed.DayNumber, dailyPts, completedDays, ch.TotalDays))

	return &domain.ChallengeReviewResult{
		Challenge:        ch,
		Submission:       reviewed,
		CompletedDays:    completedDays,
		TotalDays:        ch.TotalDays,
		DailyPoints:      dailyPts,
		BonusPoints:      bonusPts,
		JustCompletedAll: justCompletedAll,
		PointsResult:     ptsRes,
	}, nil
}

// MarkCompletionRoleGranted records that the Discord Completion Role was assigned.
func (s *ChallengeService) MarkCompletionRoleGranted(ctx context.Context, challengeID, userID string) error {
	if s.repo == nil {
		return nil
	}
	return s.repo.MarkCompletionRoleGranted(ctx, challengeID, userID)
}

// GetUserProgress returns a member's day-by-day status across the challenge.
func (s *ChallengeService) GetUserProgress(ctx context.Context, guildID, userID string) (*domain.ChallengeUserProgress, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, err
	}
	days, err := s.repo.ListDays(ctx, ch.ID)
	if err != nil {
		return nil, err
	}
	subs, err := s.repo.ListUserSubmissions(ctx, ch.ID, userID)
	if err != nil {
		return nil, err
	}
	comp, _ := s.repo.GetCompletion(ctx, ch.ID, userID)

	approved := make(map[int]bool)
	pending := make(map[int]bool)
	denied := make(map[int]bool)
	totalPts := 0

	for _, sub := range subs {
		switch sub.Status {
		case domain.ChallengeSubmissionApproved:
			if !approved[sub.DayNumber] {
				approved[sub.DayNumber] = true
				totalPts += sub.PointsAwarded
			}
		case domain.ChallengeSubmissionPending:
			pending[sub.DayNumber] = true
		case domain.ChallengeSubmissionDenied:
			denied[sub.DayNumber] = true
		}
	}
	if comp != nil {
		totalPts += comp.BonusPointsAwarded
	}

	return &domain.ChallengeUserProgress{
		Challenge:       ch,
		UserID:          userID,
		Days:            days,
		ApprovedDays:    approved,
		PendingDays:     pending,
		DeniedDays:      denied,
		CompletedCount:  len(approved),
		PendingCount:    len(pending),
		TotalPointsEarn: totalPts,
		Completion:      comp,
	}, nil
}

// GetLeaderboard returns the top participants ordered by completed days.
func (s *ChallengeService) GetLeaderboard(ctx context.Context, guildID string, limit int) (*domain.TaskingChallenge, []*domain.ChallengeLeaderboardEntry, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, nil, err
	}
	entries, err := s.repo.GetLeaderboard(ctx, ch.ID, limit)
	if err != nil {
		return nil, nil, err
	}
	return ch, entries, nil
}

// ListPendingSubmissions returns all unreviewed submissions for staff follow-up.
func (s *ChallengeService) ListPendingSubmissions(ctx context.Context, guildID string, limit int) (*domain.TaskingChallenge, []*domain.TaskingChallengeSubmission, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, nil, err
	}
	subs, err := s.repo.ListPendingSubmissions(ctx, ch.ID, limit)
	if err != nil {
		return nil, nil, err
	}
	return ch, subs, nil
}

func (s *ChallengeService) cacheChallenge(ch *domain.TaskingChallenge) {
	if ch == nil || ch.GuildID == "" {
		return
	}
	cp := *ch
	s.mu.Lock()
	s.activeByGuild[ch.GuildID] = &cp
	s.mu.Unlock()
}

func (s *ChallengeService) logAudit(ctx context.Context, actorID, targetID, action string) {
	if s.auditRepo == nil || actorID == "" {
		return
	}
	if err := s.auditRepo.LogAudit(ctx, actorID, targetID, action); err != nil {
		s.logger.Warn("failed to record challenge audit log", "action", action, "error", err)
	}
}

// ParseChallengePhotoFilename extracts the day number and optional clean title from filenames such as:
//   - "01_-_Behind_the_Identity.png" -> (1, "Behind the Identity", true)
//   - "02_-_Yes_No_Maybe.png"        -> (2, "Yes No Maybe", true)
//   - "day03_-_Warmup.jpg"           -> (3, "Warmup", true)
//   - "day01.png" / "01.png"         -> (1, "", true)
func ParseChallengePhotoFilename(filename string) (dayNum int, title string, ok bool) {
	base := filepath.Base(strings.TrimSpace(filename))
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		return 0, "", false
	}

	stem := strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base)))
	if stem == "" {
		return 0, "", false
	}

	rest := stem
	if len(rest) >= 3 && strings.EqualFold(rest[:3], "day") {
		rest = strings.TrimLeft(rest[3:], "_- ")
	}

	// Read leading ASCII digits (1..2 digits)
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 || i > 2 {
		return 0, "", false
	}

	num := 0
	for j := 0; j < i; j++ {
		num = num*10 + int(rest[j]-'0')
	}
	if num < 1 || num > 60 {
		return 0, "", false
	}

	remainder := rest[i:]
	if remainder != "" {
		first := remainder[0]
		if first != '_' && first != '-' && first != ' ' && first != '.' {
			return 0, "", false
		}
		remainder = strings.TrimLeft(remainder, "_- .")
		remainder = strings.ReplaceAll(remainder, "_", " ")
		remainder = strings.Join(strings.Fields(remainder), " ")
	}

	return num, remainder, true
}

// candidateAssetDirs returns ordered directories to scan for challenge day photos,
// gracefully handling Docker container "/app/assets/..." vs relative "app/assets/..." or "assets/...".
func (s *ChallengeService) candidateAssetDirs(ch *domain.TaskingChallenge) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		for _, expanded := range expandCandidateDirPaths(p) {
			if _, ok := seen[expanded]; !ok {
				seen[expanded] = struct{}{}
				out = append(out, expanded)
			}
		}
	}
	if ch != nil {
		add(ch.AssetsDir)
		if ch.Slug != "" {
			add(filepath.Join(s.baseAssetsDir, ch.Slug))
			add(filepath.Join("/app/assets/challenges", ch.Slug))
			add(filepath.Join("assets/challenges", ch.Slug))
			add(filepath.Join("app/assets/challenges", ch.Slug))
		}
	}
	return out
}

func (s *ChallengeService) discoverDayPhotoAcrossDirs(ch *domain.TaskingChallenge, dayNum int) (string, string) {
	var fallback string
	for _, dir := range s.candidateAssetDirs(ch) {
		path, title := discoverLocalDayPhoto(dir, dayNum)
		if path == "" {
			continue
		}
		if title != "" {
			return path, title
		}
		if fallback == "" {
			fallback = path
		}
	}
	return fallback, ""
}

// normalizeChallengeAssetsDir fixes common relative-vs-container path typos such as
// passing "app/assets/challenges/january" inside a Docker container whose WORKDIR is "/app".
func normalizeChallengeAssetsDir(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := strings.TrimPrefix(trimmed, "./")
	if strings.HasPrefix(cleaned, "app/assets/") {
		absCandidate := "/" + cleaned
		if st, err := os.Stat(absCandidate); err == nil && st.IsDir() {
			if _, relErr := os.Stat(cleaned); relErr != nil {
				return absCandidate
			}
		}
		stripped := strings.TrimPrefix(cleaned, "app/")
		if st, err := os.Stat(stripped); err == nil && st.IsDir() {
			if _, relErr := os.Stat(cleaned); relErr != nil {
				return stripped
			}
		}
	}
	return trimmed
}

func expandCandidateDirPaths(raw string) []string {
	norm := normalizeChallengeAssetsDir(raw)
	candidates := []string{norm}
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "./")
	if strings.HasPrefix(cleaned, "app/assets/") {
		candidates = append(candidates, "/"+cleaned, strings.TrimPrefix(cleaned, "app/"))
	} else if strings.HasPrefix(cleaned, "/app/assets/") {
		candidates = append(candidates, strings.TrimPrefix(cleaned, "/app/"), strings.TrimPrefix(cleaned, "/"))
	} else if strings.HasPrefix(cleaned, "assets/") {
		candidates = append(candidates, "/app/"+cleaned, "app/"+cleaned)
	}
	return candidates
}

func expandCandidateFilePaths(raw string) []string {
	return expandCandidateDirPaths(raw)
}

// discoverLocalDayPhoto scans a server folder for a day's photo supporting both numbered title
// formats (e.g. "01_-_Behind_the_Identity.png", "02_-_Yes_No_Maybe.png") and plain formats
// ("day01.png", "01.png", etc.). Prefers a titled filename when multiple matches exist.
func discoverLocalDayPhoto(dir string, dayNum int) (string, string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", ""
	}

	var fallbackPath string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		parsedDay, parsedTitle, ok := ParseChallengePhotoFilename(entry.Name())
		if !ok || parsedDay != dayNum {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		if parsedTitle != "" {
			return fullPath, parsedTitle
		}
		if fallbackPath == "" {
			fallbackPath = fullPath
		}
	}
	return fallbackPath, ""
}
