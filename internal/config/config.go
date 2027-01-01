package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds enterprise application settings, database credentials, RBAC role mappings, and logging parameters.
type Config struct {
	Environment              string   // Runtime mode: "production" (default) or "development" (local only, forbidden on EC2)
	DiscordToken             string
	GuildID                  string
	VerifiedRoleID           string   // Role ID granted upon standard member verification (/verify-member)
	IDVerifiedRoleID         string   // Role ID granted upon 18+ photo ID verification (/id-verify)
	UnverifiedRoleID         string   // Role ID assigned automatically to unverified members on join
	JoinAskToDMRoleID        string   // Role ID ("Ask To DM") assigned automatically to members on join alongside Unverified
	AskToDMRoleID            string   // Normal "Ask To DM" Role ID on the reaction role panel (removes JoinAskToDMRoleID when claimed)
	DMsOpenRoleID            string   // "DM's Open" Role ID on the reaction role panel (removes JoinAskToDMRoleID when claimed)
	DMsClosedRoleID          string   // "DM's Closed" Role ID on the reaction role panel (removes JoinAskToDMRoleID when claimed)
	SpammerRoleID            string   // Optional: Role ID assigned to users caught by the Honeypot spam trap
	StaffRoleIDs             []string // Server Staff Role IDs (the ONLY roles able to view all general tickets & run full staff commands)
	ServerHelperRoleIDs      []string // Server Helper Role IDs (able to view/review 18+ ID verification tickets, NOT general tickets)
	IDCheckerRoleIDs         []string // ID Checker Role IDs (dedicated 18+ ID verification reviewers, NOT general tickets)
	StaffAlertChannelID      string   // Optional: Channel to send staff notifications/safeword alerts
	SafewordEmoji            string   // Optional: Reaction emoji that triggers RED (defaults to "🛑")
	DatabaseURL              string   // Full PostgreSQL connection string
	AssetsDir                string
	ChallengesAssetsDir      string // Optional: Local directory holding temporary monthly challenge day photos (default: "assets/challenges")
	LogLevel                 string
	LogFilePath              string
	LogMaxSizeMB             int
	LogMaxBackups            int
	LogMaxAgeDays            int
	LogFormat                string
	TicketCategoryID         string // Optional: Category ID where ticket channels are created
	TicketLogChannelID       string // Optional: Channel ID where ticket closures are logged
	AnnouncementChannelID    string // Optional: Channel ID where bot update announcements are posted
	HoneypotChannelID        string // Optional: Channel ID for the Honeypot spam trap channel
	QuoteChannelID           string // Optional: Channel ID for the Questionable Quotes Hall of Fame channel
	ShameBoardChannelID      string // Optional: Channel ID for the Shame Board moderation transparency channel
	TempVCCreateChannelID    string // Optional: "Create VC" voice channel; joining it spawns a temporary voice channel
	WelcomeChannelID         string   // Optional: Channel where new members get a welcome message
	RolesChannelID           string   // Optional: Reaction role (personal roles) channel linked from the welcome message
	PointsChannelID          string   // Optional: Channel outlining the Kink Utopia Community Points & Level System
	PointsLogChannelID       string   // Optional: Channel where Community Points audit events are logged
	Level1RoleID             string   // Optional: Role ID for Level 1 — The Curious (0 pts)
	Level2RoleID             string   // Optional: Role ID for Level 2 — The Socialite (100 pts)
	Level3RoleID             string   // Optional: Role ID for Level 3 — The Devoted (300 pts)
	Level4RoleID             string   // Optional: Role ID for Level 4 — The Inner Circle (600 pts; unlocks temporary lockable VCs)
	LevelRoleIDs             []string // Optional: Role IDs that unlock temporary VC creation (defaults to Level4RoleID)
	FiltersDir               string // Optional: Directory holding word filter JSON files (default: "./config/filters")
	WebPort                  string // Optional: Port for web terms/privacy/health server (default: "8080")
	WebBaseURL               string // Optional: Base public URL for terms/privacy links (default: "http://localhost:8080")
	MetricsLogPath           string // Optional: Rotating file path for time-series resource telemetry (default: "logs/metrics.jsonl")
	MetricsSampleIntervalSec int    // Optional: Seconds between resource telemetry samples into cache (default: 15)
	MetricsFlushIntervalSec  int    // Optional: Seconds between flushing cached resource telemetry to disk (default: 60)
	ServerTemplatePath       string // Optional: File path where exported server template JSON is saved/loaded (default: "config/server_template.json")
	IDsFilePath              string // Path to the file where Discord IDs were loaded from (if applicable)
}

// IsDevelopment returns true when the bot is configured to run in local development mode.
func (c *Config) IsDevelopment() bool {
	return NormalizeEnvironment(c.Environment) == EnvironmentDevelopment
}

// IsProduction returns true when the bot is configured to run in production mode.
func (c *Config) IsProduction() bool {
	return NormalizeEnvironment(c.Environment) == EnvironmentProduction
}

// TicketStaffRoleIDs returns strictly the Server Staff role IDs (excluding any role ID
// designated as a Server Helper or ID Checker) so ONLY Server Staff can see all general tickets.
func (c *Config) TicketStaffRoleIDs() []string {
	if c == nil {
		return nil
	}
	excluded := make(map[string]struct{}, len(c.ServerHelperRoleIDs)+len(c.IDCheckerRoleIDs))
	for _, id := range c.ServerHelperRoleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			excluded[trimmed] = struct{}{}
		}
	}
	for _, id := range c.IDCheckerRoleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			excluded[trimmed] = struct{}{}
		}
	}

	var result []string
	seen := make(map[string]struct{}, len(c.StaffRoleIDs))
	for _, id := range c.StaffRoleIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, isExcluded := excluded[trimmed]; isExcluded {
			continue
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			result = append(result, trimmed)
		}
	}
	return result
}

// NonTicketHelperAndCheckerRoleIDs returns the deduplicated list of Server Helper and ID Checker
// role IDs so general support/report/bug/account-issue tickets can explicitly deny ViewChannel to them.
func (c *Config) NonTicketHelperAndCheckerRoleIDs() []string {
	if c == nil {
		return nil
	}
	var result []string
	seen := make(map[string]struct{})
	for _, list := range [][]string{c.ServerHelperRoleIDs, c.IDCheckerRoleIDs} {
		for _, id := range list {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				continue
			}
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				result = append(result, trimmed)
			}
		}
	}
	return result
}

// IDVerifyReviewerRoleIDs returns the deduplicated union of Server Staff, Server Helpers, and ID Checkers,
// all of whom are authorized to view and process 18+ ID Verification tickets.
func (c *Config) IDVerifyReviewerRoleIDs() []string {
	if c == nil {
		return nil
	}
	var result []string
	seen := make(map[string]struct{})
	for _, list := range [][]string{c.StaffRoleIDs, c.ServerHelperRoleIDs, c.IDCheckerRoleIDs} {
		for _, id := range list {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				continue
			}
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				result = append(result, trimmed)
			}
		}
	}
	return result
}

// TempVoiceLevelRoleIDs returns the deduplicated list of role IDs that unlock temporary lockable voice channels.
// Per Kink Utopia Community Levels, Level 4 — The Inner Circle unlocks temporary lockable voice channels
// (plus any explicitly configured LevelRoleIDs for backward compatibility).
func (c *Config) TempVoiceLevelRoleIDs() []string {
	if c == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return
		}
		if _, exists := seen[trimmed]; !exists {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	add(c.Level4RoleID)
	for _, id := range c.LevelRoleIDs {
		add(id)
	}
	return out
}

// AllConfiguredLevelRoleIDs returns all configured Community Level role IDs (Level 1..4 and LevelRoleIDs).
func (c *Config) AllConfiguredLevelRoleIDs() []string {
	if c == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	for _, id := range append([]string{c.Level1RoleID, c.Level2RoleID, c.Level3RoleID, c.Level4RoleID}, c.LevelRoleIDs...) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; !exists {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

// DiscordIDs represents Discord snowflake identifiers and non-secret runtime settings
// loaded from a dedicated JSON configuration file (e.g., config/discord_ids.json).
type DiscordIDs struct {
	Environment           string   `json:"environment,omitempty"`
	GuildID               string   `json:"guild_id"`
	VerifiedRoleID        string   `json:"verified_role_id"`
	IDVerifiedRoleID      string   `json:"id_verified_role_id"`
	UnverifiedRoleID      string   `json:"unverified_role_id"`
	JoinAskToDMRoleID     string   `json:"join_ask_to_dm_role_id,omitempty"`
	AskToDMRoleID         string   `json:"ask_to_dm_role_id,omitempty"`
	DMsOpenRoleID         string   `json:"dms_open_role_id,omitempty"`
	DMsClosedRoleID       string   `json:"dms_closed_role_id,omitempty"`
	SpammerRoleID         string   `json:"spammer_role_id,omitempty"`
	StaffRoleIDs          []string `json:"staff_role_ids"`
	ServerHelperRoleIDs   []string `json:"server_helper_role_ids,omitempty"`
	IDCheckerRoleIDs      []string `json:"id_checker_role_ids,omitempty"`
	IDReviewerRoleIDs     []string `json:"id_reviewer_role_ids,omitempty"`
	TicketCategoryID      string   `json:"ticket_category_id"`
	TicketLogChannelID    string   `json:"ticket_log_channel_id"`
	StaffAlertChannelID   string   `json:"staff_alert_channel_id"`
	AnnouncementChannelID string   `json:"announcement_channel_id,omitempty"`
	HoneypotChannelID     string   `json:"honeypot_channel_id,omitempty"`
	QuoteChannelID        string   `json:"quote_channel_id,omitempty"`
	ShameBoardChannelID   string   `json:"shame_board_channel_id,omitempty"`
	TempVCCreateChannelID string   `json:"temp_vc_create_channel_id,omitempty"`
	WelcomeChannelID      string   `json:"welcome_channel_id,omitempty"`
	RolesChannelID        string   `json:"roles_channel_id,omitempty"`
	PointsChannelID       string   `json:"points_channel_id,omitempty"`
	PointsLogChannelID    string   `json:"points_log_channel_id,omitempty"`
	Level1RoleID          string   `json:"level_1_role_id,omitempty"`
	Level2RoleID          string   `json:"level_2_role_id,omitempty"`
	Level3RoleID          string   `json:"level_3_role_id,omitempty"`
	Level4RoleID          string   `json:"level_4_role_id,omitempty"`
	LevelRoleIDs          []string `json:"level_role_ids,omitempty"`
	WebBaseURL            string   `json:"web_base_url,omitempty"`

	// Supports nested structure: "roles": { ... }, "channels": { ... }, "settings": { ... }
	Roles struct {
		VerifiedRoleID      string   `json:"verified_role_id"`
		IDVerifiedRoleID    string   `json:"id_verified_role_id"`
		UnverifiedRoleID    string   `json:"unverified_role_id"`
		JoinAskToDMRoleID   string   `json:"join_ask_to_dm_role_id,omitempty"`
		AskToDMRoleID       string   `json:"ask_to_dm_role_id,omitempty"`
		DMsOpenRoleID       string   `json:"dms_open_role_id,omitempty"`
		DMsClosedRoleID     string   `json:"dms_closed_role_id,omitempty"`
		SpammerRoleID       string   `json:"spammer_role_id,omitempty"`
		StaffRoleIDs        []string `json:"staff_role_ids"`
		ServerStaffRoleIDs  []string `json:"server_staff_role_ids,omitempty"`
		ServerHelperRoleIDs []string `json:"server_helper_role_ids,omitempty"`
		HelperRoleIDs       []string `json:"helper_role_ids,omitempty"`
		IDCheckerRoleIDs    []string `json:"id_checker_role_ids,omitempty"`
		IDReviewerRoleIDs   []string `json:"id_reviewer_role_ids,omitempty"`
		Level1RoleID        string   `json:"level_1_role_id,omitempty"`
		Level2RoleID        string   `json:"level_2_role_id,omitempty"`
		Level3RoleID        string   `json:"level_3_role_id,omitempty"`
		Level4RoleID        string   `json:"level_4_role_id,omitempty"`
		LevelRoleIDs        []string `json:"level_role_ids,omitempty"`
	} `json:"roles"`

	Channels struct {
		TicketCategoryID      string `json:"ticket_category_id"`
		TicketLogChannelID    string `json:"ticket_log_channel_id"`
		StaffAlertChannelID   string `json:"staff_alert_channel_id"`
		AnnouncementChannelID string `json:"announcement_channel_id,omitempty"`
		HoneypotChannelID     string `json:"honeypot_channel_id,omitempty"`
		QuoteChannelID        string `json:"quote_channel_id,omitempty"`
		ShameBoardChannelID   string `json:"shame_board_channel_id,omitempty"`
		TempVCCreateChannelID string `json:"temp_vc_create_channel_id,omitempty"`
		WelcomeChannelID      string `json:"welcome_channel_id,omitempty"`
		RolesChannelID        string `json:"roles_channel_id,omitempty"`
		PointsChannelID       string `json:"points_channel_id,omitempty"`
		PointsLogChannelID    string `json:"points_log_channel_id,omitempty"`
	} `json:"channels"`

	Settings struct {
		Environment              string `json:"environment,omitempty"`
		SafewordEmoji            string `json:"safeword_emoji"`
		LogLevel                 string `json:"log_level"`
		LogFilePath              string `json:"log_file_path"`
		MetricsLogPath           string `json:"metrics_log_path"`
		MetricsSampleIntervalSec int    `json:"metrics_sample_interval_sec"`
		MetricsFlushIntervalSec  int    `json:"metrics_flush_interval_sec"`
		WebPort                  string `json:"web_port"`
		WebBaseURL               string `json:"web_base_url,omitempty"`
		ServerTemplatePath       string `json:"server_template_path,omitempty"`
	} `json:"settings"`
}

// LoadDiscordIDsFile reads and parses a dedicated JSON configuration file containing server IDs.
func LoadDiscordIDsFile(filePath string) (*DiscordIDs, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	var ids DiscordIDs
	if err := json.Unmarshal(data, &ids); err != nil {
		return nil, fmt.Errorf("parsing discord IDs json file %s: %w", filePath, err)
	}

	// Consolidate nested values into top-level fields if top-level was blank
	if ids.Environment == "" && ids.Settings.Environment != "" {
		ids.Environment = ids.Settings.Environment
	}
	if ids.VerifiedRoleID == "" && ids.Roles.VerifiedRoleID != "" {
		ids.VerifiedRoleID = ids.Roles.VerifiedRoleID
	}
	if ids.IDVerifiedRoleID == "" && ids.Roles.IDVerifiedRoleID != "" {
		ids.IDVerifiedRoleID = ids.Roles.IDVerifiedRoleID
	}
	if ids.UnverifiedRoleID == "" && ids.Roles.UnverifiedRoleID != "" {
		ids.UnverifiedRoleID = ids.Roles.UnverifiedRoleID
	}
	if ids.JoinAskToDMRoleID == "" && ids.Roles.JoinAskToDMRoleID != "" {
		ids.JoinAskToDMRoleID = ids.Roles.JoinAskToDMRoleID
	}
	if ids.AskToDMRoleID == "" && ids.Roles.AskToDMRoleID != "" {
		ids.AskToDMRoleID = ids.Roles.AskToDMRoleID
	}
	if ids.DMsOpenRoleID == "" && ids.Roles.DMsOpenRoleID != "" {
		ids.DMsOpenRoleID = ids.Roles.DMsOpenRoleID
	}
	if ids.DMsClosedRoleID == "" && ids.Roles.DMsClosedRoleID != "" {
		ids.DMsClosedRoleID = ids.Roles.DMsClosedRoleID
	}
	if ids.SpammerRoleID == "" && ids.Roles.SpammerRoleID != "" {
		ids.SpammerRoleID = ids.Roles.SpammerRoleID
	}
	if len(ids.StaffRoleIDs) == 0 {
		if len(ids.Roles.ServerStaffRoleIDs) > 0 {
			ids.StaffRoleIDs = ids.Roles.ServerStaffRoleIDs
		} else if len(ids.Roles.StaffRoleIDs) > 0 {
			ids.StaffRoleIDs = ids.Roles.StaffRoleIDs
		}
	}
	if len(ids.ServerHelperRoleIDs) == 0 {
		if len(ids.Roles.ServerHelperRoleIDs) > 0 {
			ids.ServerHelperRoleIDs = ids.Roles.ServerHelperRoleIDs
		} else if len(ids.Roles.HelperRoleIDs) > 0 {
			ids.ServerHelperRoleIDs = ids.Roles.HelperRoleIDs
		}
	}
	if len(ids.IDCheckerRoleIDs) == 0 && len(ids.Roles.IDCheckerRoleIDs) > 0 {
		ids.IDCheckerRoleIDs = ids.Roles.IDCheckerRoleIDs
	}
	for _, revID := range append(ids.IDReviewerRoleIDs, ids.Roles.IDReviewerRoleIDs...) {
		if trimmed := strings.TrimSpace(revID); trimmed != "" {
			ids.IDCheckerRoleIDs = append(ids.IDCheckerRoleIDs, trimmed)
		}
	}
	if ids.TicketCategoryID == "" && ids.Channels.TicketCategoryID != "" {
		ids.TicketCategoryID = ids.Channels.TicketCategoryID
	}
	if ids.TicketLogChannelID == "" && ids.Channels.TicketLogChannelID != "" {
		ids.TicketLogChannelID = ids.Channels.TicketLogChannelID
	}
	if ids.StaffAlertChannelID == "" && ids.Channels.StaffAlertChannelID != "" {
		ids.StaffAlertChannelID = ids.Channels.StaffAlertChannelID
	}
	if ids.AnnouncementChannelID == "" && ids.Channels.AnnouncementChannelID != "" {
		ids.AnnouncementChannelID = ids.Channels.AnnouncementChannelID
	}
	if ids.HoneypotChannelID == "" && ids.Channels.HoneypotChannelID != "" {
		ids.HoneypotChannelID = ids.Channels.HoneypotChannelID
	}
	if ids.QuoteChannelID == "" && ids.Channels.QuoteChannelID != "" {
		ids.QuoteChannelID = ids.Channels.QuoteChannelID
	}
	if ids.ShameBoardChannelID == "" && ids.Channels.ShameBoardChannelID != "" {
		ids.ShameBoardChannelID = ids.Channels.ShameBoardChannelID
	}
	if ids.TempVCCreateChannelID == "" && ids.Channels.TempVCCreateChannelID != "" {
		ids.TempVCCreateChannelID = ids.Channels.TempVCCreateChannelID
	}
	if len(ids.LevelRoleIDs) == 0 && len(ids.Roles.LevelRoleIDs) > 0 {
		ids.LevelRoleIDs = ids.Roles.LevelRoleIDs
	}
	if ids.Level1RoleID == "" && ids.Roles.Level1RoleID != "" {
		ids.Level1RoleID = ids.Roles.Level1RoleID
	}
	if ids.Level2RoleID == "" && ids.Roles.Level2RoleID != "" {
		ids.Level2RoleID = ids.Roles.Level2RoleID
	}
	if ids.Level3RoleID == "" && ids.Roles.Level3RoleID != "" {
		ids.Level3RoleID = ids.Roles.Level3RoleID
	}
	if ids.Level4RoleID == "" && ids.Roles.Level4RoleID != "" {
		ids.Level4RoleID = ids.Roles.Level4RoleID
	}
	if ids.WelcomeChannelID == "" {
		ids.WelcomeChannelID = ids.Channels.WelcomeChannelID
	}
	if ids.RolesChannelID == "" {
		ids.RolesChannelID = ids.Channels.RolesChannelID
	}
	if ids.PointsChannelID == "" && ids.Channels.PointsChannelID != "" {
		ids.PointsChannelID = ids.Channels.PointsChannelID
	}
	if ids.PointsLogChannelID == "" && ids.Channels.PointsLogChannelID != "" {
		ids.PointsLogChannelID = ids.Channels.PointsLogChannelID
	}
	if ids.WebBaseURL == "" && ids.Settings.WebBaseURL != "" {
		ids.WebBaseURL = ids.Settings.WebBaseURL
	}

	return &ids, nil
}

// NormalizeWebBaseURL guarantees a well-formed HTTP/HTTPS base URL without trailing slashes
// so Discord LinkButtons (/terms, /privacy) never fail validation if a bare domain is supplied.
func NormalizeWebBaseURL(raw string, defaultPort string) string {
	trimmed := strings.TrimSpace(raw)
	if defaultPort == "" {
		defaultPort = "8080"
	}
	if trimmed == "" {
		return fmt.Sprintf("http://localhost:%s", defaultPort)
	}
	trimmed = strings.TrimRight(trimmed, "/")
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return trimmed
	}
	if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(lower, "127.0.0.1") {
		return "http://" + trimmed
	}
	return "https://" + trimmed
}

// Load parses configuration from external JSON files and environment variables.
func Load() (*Config, error) {
	// 0. Determine requested runtime environment ("production" vs "development")
	rawEnv := os.Getenv("APP_ENV")
	if rawEnv == "" {
		rawEnv = os.Getenv("SYN_ENV")
	}

	// 1. Attempt to load Discord IDs from external configuration file
	idsPath := os.Getenv("DISCORD_IDS_FILE")
	if idsPath == "" {
		idsPath = os.Getenv("DISCORD_RESOURCES_FILE")
	}

	var fileIDs *DiscordIDs
	var resolvedIDsPath string

	candidates := []string{}
	if idsPath != "" {
		candidates = append(candidates, idsPath)
	} else {
		if NormalizeEnvironment(rawEnv) == EnvironmentDevelopment {
			candidates = append(candidates, "config/discord_ids.dev.json", "discord_ids.dev.json")
		}
		candidates = append(candidates, "config/discord_ids.json", "config/ids.json", "discord_ids.json", "ids.json")
	}

	for _, cand := range candidates {
		if _, err := os.Stat(cand); err == nil {
			parsed, err := LoadDiscordIDsFile(cand)
			if err == nil {
				fileIDs = parsed
				resolvedIDsPath = cand
				break
			}
		}
	}

	if rawEnv == "" && fileIDs != nil && fileIDs.Environment != "" {
		rawEnv = fileIDs.Environment
	}
	envMode := NormalizeEnvironment(rawEnv)

	guildID := ""
	verifiedRoleID := ""
	idVerifiedRoleID := ""
	unverifiedRoleID := ""
	joinAskToDMRoleID := ""
	askToDMRoleID := ""
	dmsOpenRoleID := ""
	dmsClosedRoleID := ""
	spammerRoleID := ""
	var staffRoles []string
	var serverHelperRoles []string
	var idCheckerRoles []string
	ticketCat := ""
	ticketLog := ""
	staffAlertChan := ""
	announcementChan := ""
	honeypotChan := ""
	quoteChan := ""
	shameBoardChan := ""
	tempVCCreateChan := ""
	welcomeChan := ""
	rolesChan := ""
	pointsChan := ""
	pointsLogChan := ""
	level1Role := ""
	level2Role := ""
	level3Role := ""
	level4Role := ""
	var levelRoles []string

	if fileIDs != nil {
		guildID = fileIDs.GuildID
		verifiedRoleID = fileIDs.VerifiedRoleID
		idVerifiedRoleID = fileIDs.IDVerifiedRoleID
		unverifiedRoleID = fileIDs.UnverifiedRoleID
		joinAskToDMRoleID = fileIDs.JoinAskToDMRoleID
		askToDMRoleID = fileIDs.AskToDMRoleID
		dmsOpenRoleID = fileIDs.DMsOpenRoleID
		dmsClosedRoleID = fileIDs.DMsClosedRoleID
		spammerRoleID = fileIDs.SpammerRoleID
		staffRoles = fileIDs.StaffRoleIDs
		serverHelperRoles = fileIDs.ServerHelperRoleIDs
		idCheckerRoles = fileIDs.IDCheckerRoleIDs
		ticketCat = fileIDs.TicketCategoryID
		ticketLog = fileIDs.TicketLogChannelID
		staffAlertChan = fileIDs.StaffAlertChannelID
		announcementChan = fileIDs.AnnouncementChannelID
		honeypotChan = fileIDs.HoneypotChannelID
		quoteChan = fileIDs.QuoteChannelID
		shameBoardChan = fileIDs.ShameBoardChannelID
		tempVCCreateChan = fileIDs.TempVCCreateChannelID
		welcomeChan = fileIDs.WelcomeChannelID
		rolesChan = fileIDs.RolesChannelID
		pointsChan = fileIDs.PointsChannelID
		pointsLogChan = fileIDs.PointsLogChannelID
		level1Role = fileIDs.Level1RoleID
		level2Role = fileIDs.Level2RoleID
		level3Role = fileIDs.Level3RoleID
		level4Role = fileIDs.Level4RoleID
		levelRoles = fileIDs.LevelRoleIDs
	}

	// 2. Fallback to environment variables if not populated by external IDs file
	if guildID == "" {
		guildID = os.Getenv("DISCORD_GUILD_ID")
	}
	if verifiedRoleID == "" {
		verifiedRoleID = os.Getenv("DISCORD_VERIFIED_ROLE_ID")
	}
	if idVerifiedRoleID == "" {
		idVerifiedRoleID = os.Getenv("DISCORD_ID_VERIFIED_ROLE_ID")
		if idVerifiedRoleID == "" {
			idVerifiedRoleID = os.Getenv("ID_VERIFIED_ROLE_ID")
		}
	}
	if unverifiedRoleID == "" {
		unverifiedRoleID = os.Getenv("DISCORD_UNVERIFIED_ROLE_ID")
	}
	if joinAskToDMRoleID == "" {
		joinAskToDMRoleID = strings.TrimSpace(os.Getenv("DISCORD_JOIN_ASK_TO_DM_ROLE_ID"))
	}
	if askToDMRoleID == "" {
		askToDMRoleID = strings.TrimSpace(os.Getenv("DISCORD_ASK_TO_DM_ROLE_ID"))
	}
	if dmsOpenRoleID == "" {
		dmsOpenRoleID = strings.TrimSpace(os.Getenv("DISCORD_DMS_OPEN_ROLE_ID"))
	}
	if dmsClosedRoleID == "" {
		dmsClosedRoleID = strings.TrimSpace(os.Getenv("DISCORD_DMS_CLOSED_ROLE_ID"))
	}
	if spammerRoleID == "" {
		spammerRoleID = strings.TrimSpace(os.Getenv("DISCORD_SPAMMER_ROLE_ID"))
		if spammerRoleID == "" {
			spammerRoleID = strings.TrimSpace(os.Getenv("SPAMMER_ROLE_ID"))
		}
	}
	if len(staffRoles) == 0 {
		rawRoles := os.Getenv("DISCORD_STAFF_ROLE_IDS")
		if rawRoles == "" {
			rawRoles = os.Getenv("ALLOWED_VERIFIER_ROLE_IDS")
		}
		for _, r := range strings.Split(rawRoles, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				staffRoles = append(staffRoles, trimmed)
			}
		}
	}
	if len(serverHelperRoles) == 0 {
		rawHelpers := os.Getenv("DISCORD_SERVER_HELPER_ROLE_IDS")
		if rawHelpers == "" {
			rawHelpers = os.Getenv("SERVER_HELPER_ROLE_IDS")
		}
		for _, r := range strings.Split(rawHelpers, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				serverHelperRoles = append(serverHelperRoles, trimmed)
			}
		}
	}
	if len(idCheckerRoles) == 0 {
		rawCheckers := os.Getenv("DISCORD_ID_CHECKER_ROLE_IDS")
		if rawCheckers == "" {
			rawCheckers = os.Getenv("ID_CHECKER_ROLE_IDS")
		}
		if rawCheckers == "" {
			rawCheckers = os.Getenv("DISCORD_ID_REVIEWER_ROLE_IDS")
		}
		if rawCheckers == "" {
			rawCheckers = os.Getenv("ID_REVIEWER_ROLE_IDS")
		}
		for _, r := range strings.Split(rawCheckers, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				idCheckerRoles = append(idCheckerRoles, trimmed)
			}
		}
	}
	if ticketCat == "" {
		ticketCat = os.Getenv("DISCORD_TICKET_CATEGORY_ID")
		if ticketCat == "" {
			ticketCat = os.Getenv("TICKET_CATEGORY_ID")
		}
	}
	if ticketLog == "" {
		ticketLog = os.Getenv("DISCORD_TICKET_LOG_CHANNEL_ID")
		if ticketLog == "" {
			ticketLog = os.Getenv("TICKET_LOG_CHANNEL_ID")
		}
	}
	if staffAlertChan == "" {
		staffAlertChan = strings.TrimSpace(os.Getenv("STAFF_ALERT_CHANNEL_ID"))
	}
	if announcementChan == "" {
		announcementChan = strings.TrimSpace(os.Getenv("DISCORD_ANNOUNCEMENT_CHANNEL_ID"))
		if announcementChan == "" {
			announcementChan = strings.TrimSpace(os.Getenv("ANNOUNCEMENT_CHANNEL_ID"))
		}
	}
	if honeypotChan == "" {
		honeypotChan = strings.TrimSpace(os.Getenv("DISCORD_HONEYPOT_CHANNEL_ID"))
		if honeypotChan == "" {
			honeypotChan = strings.TrimSpace(os.Getenv("HONEYPOT_CHANNEL_ID"))
		}
	}
	if quoteChan == "" {
		quoteChan = strings.TrimSpace(os.Getenv("DISCORD_QUOTE_CHANNEL_ID"))
		if quoteChan == "" {
			quoteChan = strings.TrimSpace(os.Getenv("QUOTE_CHANNEL_ID"))
		}
	}
	if shameBoardChan == "" {
		shameBoardChan = strings.TrimSpace(os.Getenv("DISCORD_SHAME_BOARD_CHANNEL_ID"))
		if shameBoardChan == "" {
			shameBoardChan = strings.TrimSpace(os.Getenv("SHAME_BOARD_CHANNEL_ID"))
		}
	}

	if tempVCCreateChan == "" {
		tempVCCreateChan = strings.TrimSpace(os.Getenv("DISCORD_TEMP_VC_CREATE_CHANNEL_ID"))
	}
	if welcomeChan == "" {
		welcomeChan = strings.TrimSpace(os.Getenv("DISCORD_WELCOME_CHANNEL_ID"))
	}
	if rolesChan == "" {
		rolesChan = strings.TrimSpace(os.Getenv("DISCORD_ROLES_CHANNEL_ID"))
	}
	if pointsChan == "" {
		pointsChan = strings.TrimSpace(os.Getenv("DISCORD_POINTS_CHANNEL_ID"))
		if pointsChan == "" {
			pointsChan = strings.TrimSpace(os.Getenv("POINTS_CHANNEL_ID"))
		}
	}
	if pointsLogChan == "" {
		pointsLogChan = strings.TrimSpace(os.Getenv("DISCORD_POINTS_LOG_CHANNEL_ID"))
		if pointsLogChan == "" {
			pointsLogChan = strings.TrimSpace(os.Getenv("POINTS_LOG_CHANNEL_ID"))
		}
	}
	if level1Role == "" {
		level1Role = strings.TrimSpace(os.Getenv("DISCORD_LEVEL_1_ROLE_ID"))
	}
	if level2Role == "" {
		level2Role = strings.TrimSpace(os.Getenv("DISCORD_LEVEL_2_ROLE_ID"))
	}
	if level3Role == "" {
		level3Role = strings.TrimSpace(os.Getenv("DISCORD_LEVEL_3_ROLE_ID"))
	}
	if level4Role == "" {
		level4Role = strings.TrimSpace(os.Getenv("DISCORD_LEVEL_4_ROLE_ID"))
	}
	if len(levelRoles) == 0 {
		for _, r := range strings.Split(os.Getenv("DISCORD_LEVEL_ROLE_IDS"), ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				levelRoles = append(levelRoles, trimmed)
			}
		}
	}

	safewordEmoji := strings.TrimSpace(os.Getenv("SAFEWORD_EMOJI"))
	if safewordEmoji == "" && fileIDs != nil && fileIDs.Settings.SafewordEmoji != "" {
		safewordEmoji = strings.TrimSpace(fileIDs.Settings.SafewordEmoji)
	}
	if safewordEmoji == "" {
		safewordEmoji = "🛑"
	}

	// 3. Infrastructure & Secrets (Database, Logging, Telemetry, Tokens)
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbUser := os.Getenv("DB_USER")
		dbPass := os.Getenv("DB_PASSWORD")
		dbHost := os.Getenv("DB_HOST")
		dbPort := os.Getenv("DB_PORT")
		dbName := os.Getenv("DB_NAME")
		dbSSL := os.Getenv("DB_SSLMODE")
		if dbSSL == "" {
			dbSSL = "disable" // Internal Docker network default; use "verify-full" for AWS RDS
		}
		if dbUser != "" && dbHost != "" && dbName != "" {
			dbURL = fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=%s",
				dbUser, dbPass, dbHost, dbPort, dbName, dbSSL)
		}
	}

	assetsDir := os.Getenv("ASSETS_DIR")
	if assetsDir == "" {
		assetsDir = "/app/assets/panels"
	}

	challengesAssetsDir := strings.TrimSpace(os.Getenv("CHALLENGES_ASSETS_DIR"))
	if challengesAssetsDir == "" {
		challengesAssetsDir = "assets/challenges"
	}

	logLevel := os.Getenv("LOG_LEVEL")
	if logLevel == "" && fileIDs != nil && fileIDs.Settings.LogLevel != "" {
		logLevel = fileIDs.Settings.LogLevel
	}

	logFilePath := os.Getenv("LOG_FILE_PATH")
	if logFilePath == "" && fileIDs != nil && fileIDs.Settings.LogFilePath != "" {
		logFilePath = fileIDs.Settings.LogFilePath
	}
	if logFilePath == "" {
		logFilePath = "logs/syn.log"
	}

	logMaxSize := parseIntEnv("LOG_MAX_SIZE_MB", 10)
	logMaxBackups := parseIntEnv("LOG_MAX_BACKUPS", 5)
	logMaxAge := parseIntEnv("LOG_MAX_AGE_DAYS", 30)

	logFormat := os.Getenv("LOG_FORMAT")
	if logFormat == "" {
		logFormat = "json"
	}

	metricsLogPath := os.Getenv("METRICS_LOG_PATH")
	if metricsLogPath == "" && fileIDs != nil && fileIDs.Settings.MetricsLogPath != "" {
		metricsLogPath = fileIDs.Settings.MetricsLogPath
	}
	if metricsLogPath == "" {
		metricsLogPath = "logs/metrics.jsonl"
	}

	defaultSampleSec := 15
	if fileIDs != nil && fileIDs.Settings.MetricsSampleIntervalSec > 0 {
		defaultSampleSec = fileIDs.Settings.MetricsSampleIntervalSec
	}
	metricsSampleSec := parseIntEnv("METRICS_SAMPLE_INTERVAL_SEC", defaultSampleSec)

	defaultFlushSec := 60
	if fileIDs != nil && fileIDs.Settings.MetricsFlushIntervalSec > 0 {
		defaultFlushSec = fileIDs.Settings.MetricsFlushIntervalSec
	}
	metricsFlushSec := parseIntEnv("METRICS_FLUSH_INTERVAL_SEC", defaultFlushSec)

	filtersDir := os.Getenv("FILTERS_DIR")
	if filtersDir == "" {
		filtersDir = "./config/filters"
	}

	webPort := os.Getenv("WEB_PORT")
	if webPort == "" && fileIDs != nil && fileIDs.Settings.WebPort != "" {
		webPort = fileIDs.Settings.WebPort
	}
	if webPort == "" {
		webPort = "8080"
	}

	webBaseURL := strings.TrimSpace(os.Getenv("WEB_BASE_URL"))
	if webBaseURL == "" && fileIDs != nil && fileIDs.WebBaseURL != "" {
		webBaseURL = strings.TrimSpace(fileIDs.WebBaseURL)
	}
	webBaseURL = NormalizeWebBaseURL(webBaseURL, webPort)

	serverTemplatePath := strings.TrimSpace(os.Getenv("SERVER_TEMPLATE_PATH"))
	if serverTemplatePath == "" && fileIDs != nil && fileIDs.Settings.ServerTemplatePath != "" {
		serverTemplatePath = strings.TrimSpace(fileIDs.Settings.ServerTemplatePath)
	}
	if serverTemplatePath == "" {
		serverTemplatePath = "config/server_template.json"
	}

	cfg := &Config{
		Environment:              envMode,
		DiscordToken:             os.Getenv("DISCORD_TOKEN"),
		GuildID:                  guildID,
		VerifiedRoleID:           verifiedRoleID,
		IDVerifiedRoleID:         idVerifiedRoleID,
		UnverifiedRoleID:         unverifiedRoleID,
		JoinAskToDMRoleID:        joinAskToDMRoleID,
		AskToDMRoleID:            askToDMRoleID,
		DMsOpenRoleID:            dmsOpenRoleID,
		DMsClosedRoleID:          dmsClosedRoleID,
		SpammerRoleID:            spammerRoleID,
		StaffRoleIDs:             staffRoles,
		ServerHelperRoleIDs:      serverHelperRoles,
		IDCheckerRoleIDs:         idCheckerRoles,
		StaffAlertChannelID:      staffAlertChan,
		SafewordEmoji:            safewordEmoji,
		DatabaseURL:              dbURL,
		LogLevel:                 logLevel,
		AssetsDir:                assetsDir,
		ChallengesAssetsDir:      challengesAssetsDir,
		LogFilePath:              logFilePath,
		LogMaxSizeMB:             logMaxSize,
		LogMaxBackups:            logMaxBackups,
		LogMaxAgeDays:            logMaxAge,
		LogFormat:                logFormat,
		TicketCategoryID:         ticketCat,
		TicketLogChannelID:       ticketLog,
		AnnouncementChannelID:    announcementChan,
		HoneypotChannelID:        honeypotChan,
		QuoteChannelID:           quoteChan,
		ShameBoardChannelID:      shameBoardChan,
		TempVCCreateChannelID:    tempVCCreateChan,
		WelcomeChannelID:         welcomeChan,
		RolesChannelID:           rolesChan,
		PointsChannelID:          pointsChan,
		PointsLogChannelID:       pointsLogChan,
		Level1RoleID:             level1Role,
		Level2RoleID:             level2Role,
		Level3RoleID:             level3Role,
		Level4RoleID:             level4Role,
		LevelRoleIDs:             levelRoles,
		FiltersDir:               filtersDir,
		WebPort:                  webPort,
		WebBaseURL:               webBaseURL,
		MetricsLogPath:           metricsLogPath,
		MetricsSampleIntervalSec: metricsSampleSec,
		MetricsFlushIntervalSec:  metricsFlushSec,
		ServerTemplatePath:       serverTemplatePath,
		IDsFilePath:              resolvedIDsPath,
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// Validate ensures the bot will not start in an insecure or unconfigured state.
func (c *Config) Validate() error {
	return c.ValidateWithDetector(DefaultEC2Detector())
}

// ValidateWithDetector validates configuration and enforces that development mode
// can never run on an AWS EC2 instance.
func (c *Config) ValidateWithDetector(detector *EC2Detector) error {
	envMode := NormalizeEnvironment(c.Environment)
	if envMode != EnvironmentProduction && envMode != EnvironmentDevelopment {
		return fmt.Errorf("invalid environment %q: must be 'production' or 'development'", c.Environment)
	}
	c.Environment = envMode

	if c.ServerTemplatePath == "" {
		c.ServerTemplatePath = "config/server_template.json"
	}

	if envMode == EnvironmentDevelopment && detector != nil && detector.IsEC2() {
		return errors.New("security violation: development mode (APP_ENV=development) can only run locally and is forbidden on AWS EC2 instances")
	}

	if c.DiscordToken == "" {
		return errors.New("DISCORD_TOKEN is required in .env")
	}
	if c.DatabaseURL == "" {
		return errors.New("database configuration (DATABASE_URL or DB_* vars) is required in .env")
	}
	if c.GuildID == "" {
		return errors.New("guild_id is required (specify in config/discord_ids.json or DISCORD_GUILD_ID)")
	}
	if c.VerifiedRoleID == "" {
		return errors.New("verified_role_id is required (specify in config/discord_ids.json or DISCORD_VERIFIED_ROLE_ID)")
	}
	if c.IDVerifiedRoleID == "" {
		return errors.New("id_verified_role_id is required (specify in config/discord_ids.json or DISCORD_ID_VERIFIED_ROLE_ID)")
	}
	if c.UnverifiedRoleID == "" {
		return errors.New("unverified_role_id is required (specify in config/discord_ids.json or DISCORD_UNVERIFIED_ROLE_ID)")
	}
	if len(c.StaffRoleIDs) == 0 {
		return errors.New("staff_role_ids must contain at least one Staff or Server Helper role ID (specify in config/discord_ids.json or ALLOWED_VERIFIER_ROLE_IDS)")
	}
	return nil
}

func parseIntEnv(key string, fallback int) int {
	valStr := os.Getenv(key)
	if valStr == "" {
		return fallback
	}
	val, err := strconv.Atoi(valStr)
	if err != nil {
		return fallback
	}
	return val
}
