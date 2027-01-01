package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrPointsChannelNotConfigured = errors.New("community points channel is not configured")
	ErrInvalidActivity            = errors.New("unknown community points activity")
	ErrInvalidPointsAmount        = errors.New("invalid points amount")
	ErrTargetUserRequired         = errors.New("target member is required")
)

const (
	LevelCurious     = 1
	LevelSocialite   = 2
	LevelDevoted     = 3
	LevelInnerCircle = 4

	PointsThresholdLevel1 = 0
	PointsThresholdLevel2 = 100
	PointsThresholdLevel3 = 300
	PointsThresholdLevel4 = 600

	// PerkMaintenanceDays is the maximum number of days a member can go without
	// server activity before their Level 2–4 role perks are temporarily paused.
	PerkMaintenanceDays   = 14
	PerkMaintenanceWindow = PerkMaintenanceDays * 24 * time.Hour

	// DailyCheckinMinChars is the minimum trimmed character (rune) length a message
	// must contain to count as a member's daily activity check-in.
	DailyCheckinMinChars = 40

	DefaultPointsChannelName = "community-levels"

	ActivityDailyCheckin            = "daily_checkin"
	ActivityEducationalDiscussion   = "educational_discussion"
	ActivityCommunityChallenge      = "community_challenge"
	ActivityServerEvent             = "server_event"
	ActivityPhotoChallenge          = "photo_challenge"
	ActivityChallengeWin            = "challenge_win"
	ActivityHelpingNewMember           = "helping_new_member"
	ActivityExceptionalContribution    = "exceptional_contribution"
	ActivityStaffAdjustment            = "staff_adjustment"
	ActivityTaskingChallengeDaily      = "tasking_challenge_daily"
	ActivityTaskingChallengeCompletion = "tasking_challenge_completion"
)

// LevelTier describes one of the four Kink Utopia Community Levels.
type LevelTier struct {
	Level       int
	Title       string
	FullName    string
	Emoji       string
	RoleName    string
	RoleAliases []string
	MinPoints   int
	Color       int
	Summary     string
	Unlocks     []string
}

// AllLevelTiers defines the 4 official Kink Utopia Community Levels in ascending order.
var AllLevelTiers = []LevelTier{
	{
		Level:       LevelCurious,
		Title:       "THE CURIOUS",
		FullName:    "LEVEL 1 — THE CURIOUS",
		Emoji:       "✨",
		RoleName:    "Level 1 — The Curious",
		RoleAliases: []string{"level 1 — the curious", "level 1 - the curious", "level 1", "the curious"},
		MinPoints:   PointsThresholdLevel1,
		Color:       0x9B59B6,
		Summary:     "Welcome to Utopia! Everyone starts here.",
		Unlocks: []string{
			"✨ Entry into the Kink Utopia community and general discussions.",
		},
	},
	{
		Level:       LevelSocialite,
		Title:       "THE SOCIALITE",
		FullName:    "LEVEL 2 — THE SOCIALITE",
		Emoji:       "🎙️",
		RoleName:    "Level 2 — The Socialite",
		RoleAliases: []string{"level 2 — the socialite", "level 2 - the socialite", "level 2", "the socialite"},
		MinPoints:   PointsThresholdLevel2,
		Color:       0x3498DB,
		Summary:     "Unlocked at 100 points.",
		Unlocks: []string{
			"🔞 Access to NSFW content and gallery channels (age and ID verification required).",
			"🔊 Access to community voice channels, group conversations and voice activities.",
			"🎲 Access to games and movie streaming.",
		},
	},
	{
		Level:       LevelDevoted,
		Title:       "THE DEVOTED",
		FullName:    "LEVEL 3 — THE DEVOTED",
		Emoji:       "💎",
		RoleName:    "Level 3 — The Devoted",
		RoleAliases: []string{"level 3 — the devoted", "level 3 - the devoted", "level 3", "the devoted"},
		MinPoints:   PointsThresholdLevel3,
		Color:       0xE91E63,
		Summary:     "Unlocked at 300 points.",
		Unlocks: []string{
			"🎭 Exclusive community challenges.",
			"🎉 Access to special events.",
			"📊 Member polls and additional community opportunities.",
			"🏆 Additional opportunities to earn rewards.",
		},
	},
	{
		Level:       LevelInnerCircle,
		Title:       "THE INNER CIRCLE",
		FullName:    "LEVEL 4 — THE INNER CIRCLE",
		Emoji:       "👑",
		RoleName:    "Level 4 — The Inner Circle",
		RoleAliases: []string{"level 4 — the inner circle", "level 4 - the inner circle", "level 4", "the inner circle", "inner circle"},
		MinPoints:   PointsThresholdLevel4,
		Color:       0xF1C40F,
		Summary:     "Unlocked at 600 points.",
		Unlocks: []string{
			"🔐 Ability to create and manage temporary lockable voice channels.",
			"⛓️ Access to the Utopia Tasking section, including negotiated tasks, challenges and consensual D/s activities.",
			"👑 High-Protocol chat",
		},
	},
}

// LevelForPoints computes the level tier (1..4) corresponding to a given point total.
func LevelForPoints(points int) int {
	switch {
	case points >= PointsThresholdLevel4:
		return LevelInnerCircle
	case points >= PointsThresholdLevel3:
		return LevelDevoted
	case points >= PointsThresholdLevel2:
		return LevelSocialite
	default:
		return LevelCurious
	}
}

// GetLevelTier returns the LevelTier definition for level 1..4 (clamped to valid bounds).
func GetLevelTier(level int) LevelTier {
	if level < LevelCurious {
		level = LevelCurious
	}
	if level > LevelInnerCircle {
		level = LevelInnerCircle
	}
	return AllLevelTiers[level-1]
}

// NextLevelTier returns the next LevelTier above currentLevel, or false if already at Level 4.
func NextLevelTier(currentLevel int) (LevelTier, bool) {
	if currentLevel >= LevelInnerCircle {
		return LevelTier{}, false
	}
	if currentLevel < LevelCurious {
		currentLevel = LevelCurious
	}
	return AllLevelTiers[currentLevel], true
}

// PointActivity describes an official way to earn points in Kink Utopia.
type PointActivity struct {
	Key           string
	Label         string
	Emoji         string
	DefaultPoints int
	MinPoints     int
	MaxPoints     int
	DisplayPoints string
	StaffAwarded  bool
}

// AllPointActivities lists the official Kink Utopia point-earning activities.
var AllPointActivities = []PointActivity{
	{
		Key:           ActivityDailyCheckin,
		Label:         "Daily activity/check-in",
		Emoji:         "💬",
		DefaultPoints: 5,
		MinPoints:     5,
		MaxPoints:     5,
		DisplayPoints: "5",
		StaffAwarded:  false,
	},
	{
		Key:           ActivityEducationalDiscussion,
		Label:         "Educational discussion participation",
		Emoji:         "📚",
		DefaultPoints: 10,
		MinPoints:     10,
		MaxPoints:     10,
		DisplayPoints: "10",
		StaffAwarded:  true,
	},
	{
		Key:           ActivityCommunityChallenge,
		Label:         "Completing community challenges",
		Emoji:         "🎭",
		DefaultPoints: 20,
		MinPoints:     20,
		MaxPoints:     20,
		DisplayPoints: "20",
		StaffAwarded:  true,
	},
	{
		Key:           ActivityServerEvent,
		Label:         "Attending organised server events",
		Emoji:         "🎉",
		DefaultPoints: 25,
		MinPoints:     25,
		MaxPoints:     25,
		DisplayPoints: "25",
		StaffAwarded:  true,
	},
	{
		Key:           ActivityPhotoChallenge,
		Label:         "Photo challenge participation",
		Emoji:         "📸",
		DefaultPoints: 15,
		MinPoints:     15,
		MaxPoints:     15,
		DisplayPoints: "15",
		StaffAwarded:  true,
	},
	{
		Key:           ActivityChallengeWin,
		Label:         "Winning a community challenge",
		Emoji:         "🏆",
		DefaultPoints: 15,
		MinPoints:     15,
		MaxPoints:     15,
		DisplayPoints: "+15 bonus",
		StaffAwarded:  true,
	},
	{
		Key:           ActivityHelpingNewMember,
		Label:         "Helping a new member settle in",
		Emoji:         "🤝",
		DefaultPoints: 10,
		MinPoints:     10,
		MaxPoints:     10,
		DisplayPoints: "10",
		StaffAwarded:  true,
	},
	{
		Key:           ActivityExceptionalContribution,
		Label:         "Exceptional community contribution",
		Emoji:         "🌟",
		DefaultPoints: 15,
		MinPoints:     10,
		MaxPoints:     25,
		DisplayPoints: "10–25",
		StaffAwarded:  true,
	},
}

// GetPointActivity looks up an activity definition by key.
func GetPointActivity(key string) (PointActivity, bool) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	for _, act := range AllPointActivities {
		if act.Key == normalized {
			return act, true
		}
	}
	if normalized == ActivityStaffAdjustment {
		return PointActivity{
			Key:           ActivityStaffAdjustment,
			Label:         "Staff Point Review / Adjustment",
			Emoji:         "⚖️",
			DefaultPoints: 0,
			DisplayPoints: "Variable",
			StaffAwarded:  true,
		}, true
	}
	if normalized == ActivityTaskingChallengeDaily {
		return PointActivity{
			Key:           ActivityTaskingChallengeDaily,
			Label:         "Tasking Challenge — Daily Task",
			Emoji:         "⛓️",
			DefaultPoints: 5,
			MinPoints:     5,
			MaxPoints:     5,
			DisplayPoints: "5",
			StaffAwarded:  true,
		}, true
	}
	if normalized == ActivityTaskingChallengeCompletion {
		return PointActivity{
			Key:           ActivityTaskingChallengeCompletion,
			Label:         "Tasking Challenge — Full Challenge Completion",
			Emoji:         "🏆",
			DefaultPoints: 50,
			MinPoints:     50,
			MaxPoints:     50,
			DisplayPoints: "+50 bonus",
			StaffAwarded:  true,
		}, true
	}
	return PointActivity{}, false
}

// FormatActivityLabel returns a formatted emoji + label string for an activity key.
func FormatActivityLabel(key string) string {
	if act, ok := GetPointActivity(key); ok {
		return fmt.Sprintf("%s %s", act.Emoji, act.Label)
	}
	return key
}

// PointsConfig holds the guild's Community Points & Level System channel and role IDs.
type PointsConfig struct {
	GuildID        string
	ChannelID      string
	GuideMessageID string
	LogChannelID   string
	Level1RoleID   string
	Level2RoleID   string
	Level3RoleID   string
	Level4RoleID   string
	UpdatedAt      time.Time
}

// RoleIDForLevel returns the configured Discord Role ID for level 1..4.
func (c *PointsConfig) RoleIDForLevel(level int) string {
	if c == nil {
		return ""
	}
	switch level {
	case LevelCurious:
		return c.Level1RoleID
	case LevelSocialite:
		return c.Level2RoleID
	case LevelDevoted:
		return c.Level3RoleID
	case LevelInnerCircle:
		return c.Level4RoleID
	default:
		return ""
	}
}

// SetRoleIDForLevel sets the Discord Role ID for level 1..4 on PointsConfig.
func (c *PointsConfig) SetRoleIDForLevel(level int, roleID string) {
	if c == nil {
		return
	}
	roleID = strings.TrimSpace(roleID)
	switch level {
	case LevelCurious:
		c.Level1RoleID = roleID
	case LevelSocialite:
		c.Level2RoleID = roleID
	case LevelDevoted:
		c.Level3RoleID = roleID
	case LevelInnerCircle:
		c.Level4RoleID = roleID
	}
}

// MemberPoints represents a member's point balance and highest unlocked community level.
type MemberPoints struct {
	GuildID         string
	UserID          string
	Points          int
	HighestLevel    int
	LastCheckinDate *time.Time
	UpdatedAt       time.Time
}

// LastActivityAt returns the most recent activity timestamp for the member
// (comparing UpdatedAt and the end of LastCheckinDate in UTC).
func (m *MemberPoints) LastActivityAt() time.Time {
	if m == nil {
		return time.Time{}
	}
	last := m.UpdatedAt.UTC()
	if m.LastCheckinDate != nil && !m.LastCheckinDate.IsZero() {
		d := m.LastCheckinDate.UTC()
		endOfCheckinDay := time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, time.UTC)
		if endOfCheckinDay.After(last) {
			last = endOfCheckinDay
		}
	}
	return last
}

// IsPerkActive returns true if the member has been active within the 14-day PerkMaintenanceWindow
// (or if they have no activity timestamp recorded yet / are at Level 1).
func (m *MemberPoints) IsPerkActive(now time.Time) bool {
	if m == nil || m.HighestLevel < LevelSocialite {
		return true
	}
	last := m.LastActivityAt()
	if last.IsZero() {
		return true
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.UTC().Sub(last) <= PerkMaintenanceWindow
}

// PerkExpiresAt returns the UTC timestamp when the member's 14-day activity window expires
// if they do not send a message or earn points before then.
func (m *MemberPoints) PerkExpiresAt() time.Time {
	last := m.LastActivityAt()
	if last.IsZero() {
		return time.Time{}
	}
	return last.Add(PerkMaintenanceWindow)
}

// PointsAuditEntry represents an immutable ledger entry in points_audit_log.
type PointsAuditEntry struct {
	ID          string
	GuildID     string
	UserID      string
	ActorID     string
	ActivityKey string
	PointsDelta int
	PointsAfter int
	LevelBefore int
	LevelAfter  int
	Reason      string
	CreatedAt   time.Time
}

// AwardResult summarizes the outcome of a point transaction.
type AwardResult struct {
	Member           *MemberPoints
	AuditEntry       *PointsAuditEntry
	PreviousLevel    int
	NewLevel         int
	LeveledUp        bool
	AlreadyCheckedIn bool
}

// PointsRepository defines database operations for the Community Points & Level System.
type PointsRepository interface {
	SaveConfig(ctx context.Context, cfg *PointsConfig) error
	GetConfig(ctx context.Context, guildID string) (*PointsConfig, error)
	GetMemberPoints(ctx context.Context, guildID, userID string) (*MemberPoints, error)
	ApplyPointsTransaction(
		ctx context.Context,
		guildID, userID, actorID, activityKey string,
		delta int,
		reason string,
		checkinDate *time.Time,
	) (*AwardResult, error)
	GetLeaderboard(ctx context.Context, guildID string, limit int) ([]*MemberPoints, error)
	ListAuditLogs(ctx context.Context, guildID, filterUserID string, limit int) ([]*PointsAuditEntry, error)
	ListInactiveMembers(ctx context.Context, guildID string, inactiveBefore time.Time) ([]*MemberPoints, error)
}
