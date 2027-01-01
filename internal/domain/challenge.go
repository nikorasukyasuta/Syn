package domain

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	ChallengeStatusDraft     = "draft"
	ChallengeStatusActive    = "active"
	ChallengeStatusPaused    = "paused"
	ChallengeStatusCompleted = "completed"

	ChallengeSubmissionPending  = "pending"
	ChallengeSubmissionApproved = "approved"
	ChallengeSubmissionDenied   = "denied"

	DefaultChallengeTitle                  = "January Tasking Challenge"
	DefaultChallengeSlug                   = "january"
	DefaultChallengeCodePrefix             = "JAN"
	DefaultChallengeCompletionRoleName     = "Utopia Ascendant"
	DefaultChallengeSubmissionsChannelName = "challenge-zone"
	DefaultChallengeTotalDays              = 31
	DefaultChallengeWindowDays          = 2
	DefaultChallengeDailyPoints         = 5
	DefaultChallengeCompletionBonus     = 50
	DefaultChallengeDenialReason        = "Submission did not meet the daily task requirements"
	MaxChallengeSubmissionSnippetLength = 400
)

var (
	ErrChallengeNotFound                  = errors.New("no tasking challenge is configured for this server")
	ErrChallengeNotActive                 = errors.New("tasking challenge has not been started yet")
	ErrChallengeDayNotFound               = errors.New("challenge day not found")
	ErrChallengeDayAlreadyPosted          = errors.New("challenge day has already been posted")
	ErrChallengeDayNotPosted              = errors.New("this challenge day has not been unlocked yet")
	ErrChallengeDayPhotoMissing           = errors.New("photo for this challenge day has not been added yet")
	ErrChallengeSubmissionWindowClosed    = errors.New("the submission window for this day has closed")
	ErrChallengeAlreadySubmitted          = errors.New("you already have a pending or approved submission for this day")
	ErrChallengeSubmissionNotFound        = errors.New("challenge submission not found")
	ErrChallengeSubmissionAlreadyReviewed = errors.New("this submission has already been reviewed")
	ErrChallengeInvalidSchedule           = errors.New("invalid daily post time or timezone")
	ErrChallengeNotStaff                  = errors.New("only server staff can perform this action")
)

// TaskingChallenge represents a multi-day community tasking challenge (e.g. 31-day January Tasking Challenge).
type TaskingChallenge struct {
	ID                    string
	GuildID               string
	Slug                  string
	Title                 string
	TotalDays             int
	PromptsChannelID      string
	SubmissionsChannelID  string
	CompletionRoleID      string
	GuideMessageID        string
	AssetsDir             string
	CodePrefix            string
	PostTime              string // "HH:MM" in 24-hour clock for Timezone
	Timezone              string // Canonical IANA timezone name (e.g. "America/New_York")
	FirstPostAt           *time.Time
	StartedAt             *time.Time
	Status                string
	WindowDays            int
	CatchupEnabled        bool
	DailyPoints           int
	CompletionBonusPoints int
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// TaskingChallengeDay represents a single day's task prompt, photo, and submission code.
type TaskingChallengeDay struct {
	ChallengeID     string
	DayNumber       int
	Code            string
	Title           string
	Description     string
	ImagePath       string
	ImageURL        string
	PromptMessageID string
	PostedAt        *time.Time
}

// TaskingChallengeSubmission represents one member's submission for a specific challenge day.
type TaskingChallengeSubmission struct {
	ID                  string
	ChallengeID         string
	GuildID             string
	DayNumber           int
	Code                string
	UserID              string
	SubmissionChannelID string
	SubmissionMessageID string
	ThreadID            string
	ReviewMessageID     string
	ContentSnippet      string
	Status              string
	ReviewedByID        string
	ReviewReason        string
	ReviewedAt          *time.Time
	PointsAwarded       int
	CreatedAt           time.Time
}

// TaskingChallengeCompletion records when a member finishes all days of a challenge.
type TaskingChallengeCompletion struct {
	ChallengeID        string
	GuildID            string
	UserID             string
	CompletedAt        time.Time
	BonusPointsAwarded int
	RoleGranted        bool
}

// ChallengeReviewResult summarizes the outcome of a staff Approve or Deny review.
type ChallengeReviewResult struct {
	Challenge        *TaskingChallenge
	Submission       *TaskingChallengeSubmission
	CompletedDays    int
	TotalDays        int
	DailyPoints      int
	BonusPoints      int
	JustCompletedAll bool
	PointsResult     *AwardResult
}

// ChallengeUserProgress summarizes an individual member's progress across all days of the challenge.
type ChallengeUserProgress struct {
	Challenge       *TaskingChallenge
	UserID          string
	Days            []*TaskingChallengeDay
	ApprovedDays    map[int]bool
	PendingDays     map[int]bool
	DeniedDays      map[int]bool
	CompletedCount  int
	PendingCount    int
	TotalPointsEarn int
	Completion      *TaskingChallengeCompletion
}

// ChallengeLeaderboardEntry represents one row on the challenge leaderboard.
type ChallengeLeaderboardEntry struct {
	UserID        string
	CompletedDays int
	CompletedAll  bool
	LastApproved  time.Time
}

// TaskingChallengeRepository defines PostgreSQL persistence for the Monthly Tasking Challenge.
type TaskingChallengeRepository interface {
	UpsertChallenge(ctx context.Context, ch *TaskingChallenge) error
	GetLatestChallenge(ctx context.Context, guildID string) (*TaskingChallenge, error)
	GetChallengeByID(ctx context.Context, challengeID string) (*TaskingChallenge, error)
	UpdateChallengeSchedule(ctx context.Context, challengeID, postTime, timezone string, firstPostAt, startedAt time.Time, status string) error
	UpdateChallengeStatus(ctx context.Context, challengeID, status string) error
	UpdateChallengeGuideMessageID(ctx context.Context, challengeID, messageID string) error
	UpdateChallengeCatchup(ctx context.Context, challengeID string, enabled bool) error
	UpdateChallengeWindowDays(ctx context.Context, challengeID string, windowDays int) error

	UpsertDay(ctx context.Context, day *TaskingChallengeDay) error
	ListDays(ctx context.Context, challengeID string) ([]*TaskingChallengeDay, error)
	GetDayByNumber(ctx context.Context, challengeID string, dayNum int) (*TaskingChallengeDay, error)
	GetDayByCode(ctx context.Context, challengeID, code string) (*TaskingChallengeDay, error)
	MarkDayPosted(ctx context.Context, challengeID string, dayNum int, promptMessageID string, postedAt time.Time) error
	ForceMarkDayPosted(ctx context.Context, challengeID string, dayNum int, promptMessageID string, postedAt time.Time) error

	CreateSubmission(ctx context.Context, sub *TaskingChallengeSubmission) error
	UpdateSubmissionThreadAndReview(ctx context.Context, submissionID, threadID, reviewMessageID string) error
	GetSubmissionByID(ctx context.Context, submissionID string) (*TaskingChallengeSubmission, error)
	HasBlockingSubmission(ctx context.Context, challengeID, userID string, dayNum int) (bool, string, error)
	ReviewSubmission(ctx context.Context, submissionID, status, reviewerID, reason string, reviewedAt time.Time, pointsAwarded int) (*TaskingChallengeSubmission, error)
	ListPendingSubmissions(ctx context.Context, challengeID string, limit int) ([]*TaskingChallengeSubmission, error)
	ListUserSubmissions(ctx context.Context, challengeID, userID string) ([]*TaskingChallengeSubmission, error)
	CountUserApprovedDays(ctx context.Context, challengeID, userID string) (int, error)
	GetLeaderboard(ctx context.Context, challengeID string, limit int) ([]*ChallengeLeaderboardEntry, error)

	RecordCompletion(ctx context.Context, comp *TaskingChallengeCompletion) (bool, error)
	MarkCompletionRoleGranted(ctx context.Context, challengeID, userID string) error
	GetCompletion(ctx context.Context, challengeID, userID string) (*TaskingChallengeCompletion, error)
}

var slugSanitizer = regexp.MustCompile(`[^a-z0-9\-]+`)

// NormalizeChallengeSlug produces a filesystem- and URL-safe lowercase slug (e.g. "january").
func NormalizeChallengeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.ReplaceAll(s, "_", "-")
	s = slugSanitizer.ReplaceAllString(s, "")
	s = strings.Trim(s, "-")
	if s == "" {
		return DefaultChallengeSlug
	}
	return s
}

// DefaultChallengeDayCode returns the default simple uppercase submission code for a day (e.g. JAN01 .. JAN31).
func DefaultChallengeDayCode(prefix string, dayNum int) string {
	p := strings.ToUpper(strings.TrimSpace(prefix))
	if p == "" {
		p = DefaultChallengeCodePrefix
	}
	return fmt.Sprintf("%s%02d", p, dayNum)
}

// NormalizeChallengeCode standardizes a user- or staff-provided code for case-insensitive matching.
func NormalizeChallengeCode(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.Trim(cleaned, "*_`~[](){}:;.,!?'\"<>")
	return strings.ToUpper(strings.TrimSpace(cleaned))
}

// ExtractLeadingCodeToken extracts the first whitespace-separated token from a message
// and normalizes surrounding Markdown/punctuation so codes like "jan01", "**JAN01**:", or "`JAN01`" match.
func ExtractLeadingCodeToken(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	return NormalizeChallengeCode(fields[0])
}

var timezoneAliases = map[string]string{
	"UTC":  "UTC",
	"GMT":  "UTC",
	"EST":  "America/New_York",
	"EDT":  "America/New_York",
	"ET":   "America/New_York",
	"CST":  "America/Chicago",
	"CDT":  "America/Chicago",
	"CT":   "America/Chicago",
	"MST":  "America/Denver",
	"MDT":  "America/Denver",
	"MT":   "America/Denver",
	"PST":  "America/Los_Angeles",
	"PDT":  "America/Los_Angeles",
	"PT":   "America/Los_Angeles",
	"BST":  "Europe/London",
	"CET":  "Europe/Paris",
	"CEST": "Europe/Paris",
	"AEST": "Australia/Sydney",
	"AEDT": "Australia/Sydney",
}

// ParseScheduleTimeAndZone parses a daily time string ("14:30", "2:30 PM", "9:00 AM", "09:00")
// and timezone ("EST", "America/New_York", "UTC", etc.), returning canonical 24h HH:MM and IANA location.
func ParseScheduleTimeAndZone(rawTime, rawTZ string) (hour int, minute int, canonicalTime string, canonicalTZ string, loc *time.Location, err error) {
	tStr := strings.TrimSpace(rawTime)
	if tStr == "" {
		return 0, 0, "", "", nil, fmt.Errorf("%w: time is required (e.g. 12:00 or 9:00 AM)", ErrChallengeInvalidSchedule)
	}

	upperTime := strings.ToUpper(strings.Join(strings.Fields(tStr), " "))
	parsed := false
	for _, layout := range []string{"15:04", "3:04 PM", "3:04PM", "3 PM", "3PM"} {
		if tm, pErr := time.Parse(layout, upperTime); pErr == nil {
			hour = tm.Hour()
			minute = tm.Minute()
			parsed = true
			break
		}
	}
	if !parsed {
		parts := strings.Split(upperTime, ":")
		if len(parts) == 2 {
			h, hErr := strconv.Atoi(strings.TrimSpace(parts[0]))
			m, mErr := strconv.Atoi(strings.TrimSpace(parts[1]))
			if hErr == nil && mErr == nil && h >= 0 && h <= 23 && m >= 0 && m <= 59 {
				hour, minute, parsed = h, m, true
			}
		}
	}
	if !parsed {
		return 0, 0, "", "", nil, fmt.Errorf("%w: could not parse time %q (use HH:MM like 12:00 or 6:30 PM)", ErrChallengeInvalidSchedule, rawTime)
	}

	tzInput := strings.TrimSpace(rawTZ)
	if tzInput == "" {
		tzInput = "UTC"
	}
	if mapped, ok := timezoneAliases[strings.ToUpper(tzInput)]; ok {
		canonicalTZ = mapped
	} else {
		canonicalTZ = tzInput
	}

	loc, err = time.LoadLocation(canonicalTZ)
	if err != nil {
		return 0, 0, "", "", nil, fmt.Errorf("%w: unknown timezone %q (try EST, CST, MST, PST, UTC, or America/New_York)", ErrChallengeInvalidSchedule, rawTZ)
	}

	canonicalTime = fmt.Sprintf("%02d:%02d", hour, minute)
	return hour, minute, canonicalTime, canonicalTZ, loc, nil
}
