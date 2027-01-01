package version

import (
	"fmt"
	"strings"
)

// Current version and source repository constants.
const (
	CurrentVersion   = "v1.5.0"
	GitRepositoryURL = "https://github.com/nikorasukyasuta/Syn"
	ReleaseDate      = "2027-01-01"
)

// Release represents a version milestone with date and feature highlights.
type Release struct {
	Version string
	Date    string
	Changes []string
}

// History contains the chronological release log for the Syn bot.
var History = []Release{
	{
		Version: "v1.5.0",
		Date:    "2027-01-01",
		Changes: []string{
			"January 31-Day Tasking Challenge in the #january-challange Forum (/challenge, /challenge-staff, /challenge-admin) with pinned top participation & points guide",
			"Scheduled daily task photo prompts supporting numbered-title filenames (e.g. 01_-_Behind_the_Identity.png) and Discord photo uploads with simple daily codes",
			"Challenge Zone submissions with automatic discussion threads, 2-day rolling window, Admin catch-up toggle, and indefinite Staff Approve/Deny buttons",
			"Automatic challenge rewards: +5 points per approved day, immediate Utopia Ascendant role assignment and +50 bonus points upon 31/31 completion",
			"Shame Board (/shameboard) for warning transparency with infraction & issuer details, shamed-user-only apology button, and mod/admin non-contrite apology removal",
			"Enabled /warn and /warnings for non-Administrator Staff Moderators and added immediate deferral & #general welcome deduplication on 18+ ID ticket approvals",
		},
	},
	{
		Version: "v1.4.0",
		Date:    "2026-12-10",
		Changes: []string{
			"Kink Utopia Community Points & Level System (Levels 1–4) with automatic 5-pt daily check-ins (40+ char messages), stacked level roles & leaderboard (/points)",
			"Rich 'How to Earn Community Points' embed via /points earn, /points-staff post-earn, and the interactive guide button",
			"14-day activity window for Level 2–4 perks (pauses roles while inactive, preserves points, and auto-restores on your next activity)",
			"NSFW & Gallery Channel Level 2 Lock (/nsfw-channel) requiring Level 2 — The Socialite (100+ pts) and 18+ ID Verification",
			"Level 4 (The Inner Circle) Temporary Lockable Voice Channels (/vc) with room controls, join requests & auto-cleanup",
			"Quote Hall of Fame (/quote & message context menu) with community voting and weekly winning quote bot status",
			"Unified 18+ ID Verification ticket flow with a post-verification welcome in #general linking #more-kink-roles and #about-me",
		},
	},
	{
		Version: "v1.3.0",
		Date:    "2026-11-04",
		Changes: []string{
			"Automated Honeypot spam-trap channel (#⛔-do-not-type-here) with blatant warning notices to catch automated spam bots",
			"Immediate Spammer quarantine stripping existing roles, assigning Spammer role, and purging recent spam messages sent in the last 5 minutes across the server",
			"3-Day (72-hour) auto-kick timer backed by Database that survives restarts and kicks unreleased quarantined accounts",
			"Staff release controls (/unquarantine, /honeypot release, /honeypot list, /honeypot status) and interactive one-click release button on staff alerts",
			"Integrated personal /privacy-mode deletion timers with Flash & Dash photo channels, still not active yet, discussion needs to take place",
			"Added Discord API v10 IS_SPOILER attachment flag detection and retroactive scheduling for recently sent spoilered photos",
			"Elevated ticket aesthetics and copy across all 5 ticket creation flows with updated multi-photo 18+ ID verification guidelines (Government ID, Handwritten Note, Selfie with ID)",
		},
	},
	{
		Version: "v1.2.4",
		Date:    "2026-11-03",
		Changes: []string{
			"Updated dependencies and resolved minor issues",
			"Improved documentation and code readability",
			"Flash and Dash feature further enhanced with improved 30-minute auto-deletion and channel management",
			"Personal Photo Deletion (/privacy-mode) for Spoilered Images of your own posts in any channels (30m–14d; 1m override for debugging for Admins)",
			"Ask To DM role granted on users joining the server automatically to limit direct messages from other users, auto removes on claiming DM status role",
			"Already-verified members can open a new 18+ ID verification ticket, with ID Reviewers, Server Helpers, and Server Staff granted access",
		},
	},
	{
		Version: "v1.2.3",
		Date:    "2026-10-28",
		Changes: []string{
			"Enhanced Health Check (/health) with detailed resource telemetry and host metrics",
			"Improved PostgreSQL connection pool monitoring and queue statistics reporting",
			"Optimized command processing queue with better concurrency handling",
			"Bug fixes and performance improvements across the bot's core functionalities",
		},
	},
	{
		Version: "v1.2.2",
		Date:    "2026-10-27",
		Changes: []string{
			"Flash and Dash photo-only channels with automatic comment deletion, mandatory image auto-spoilering, and configurable TTL deletion timers",
			"Dedicated 18+ ID Verification system (/id-verify) with user-initiated verification panel and staff-gated approve, deny, revoke, and status commands",
			"Read-only Ticket Creation Hub channel in the ticket category with standalone, in-place updatable posts (/ticket panel, /ticket update-post) for 18+ ID Verification and all ticket flows",
			"Public web server hosting styled Terms & Conditions and Privacy Policy pages",
			"Ephemeral Discord slash commands (/terms and /privacy) displaying policy summaries and web links",
		},
	},
	{
		Version: "v1.2.1",
		Date:    "2026-10-22",
		Changes: []string{
			"Automated Server-Wide and Channel-Specific Word Filters with instant message deletion",
			"Case-insensitive in-memory word filter cache with file-based JSON configuration",
			"Staff runtime cache reload command (/filter reload [channel]) preserving cache on missing files",
			"Automatic moderation ticket provisioning on filter triggers with user and staff access",
			"Dual ticket resolution actions: [Warn User] and [Close without Warning]",
			"Permanent PostgreSQL moderation warnings audit trail with user history lookup (/warnings)",
		},
	},
	{
		Version: "v1.2.0",
		Date:    "2026-10-22",
		Changes: []string{
			"Asynchronous Command Processing Queue with worker pool for zero dropped requests",
			"Fine-grained per-user Mutex locking for thread-safe member updates and role mutations",
			"Multi-core 2-CPU EC2 and Docker optimization",
			"Dual-tier Health Check (/health) with public status and staff telemetry",
			"Bot version tracking and GitHub source code repository link (/version)",
		},
	},
	{
		Version: "v1.1.0",
		Date:    "2026-10-22",
		Changes: []string{
			"Interactive Ticket Management System with 5 categories (Verification, Report, Bug, Account, Support)",
			"Automatic embedded PostgreSQL schema migrations on bot startup",
			"Decoupled Audit Logging repository and postgres implementation",
			"In-memory token-bucket command rate limiter & 3-second SLA anti-timeout protection",
			"Dedicated external discord_ids.json configuration file",
		},
	},
	{
		Version: "v1.0.0",
		Date:    "2026-10-21",
		Changes: []string{
			"18+ Member Age Verification with automatic role swaps (/verify-member)",
			"Reaction Role panels with local EC2 image asset attachments",
			"Emergency RED Safeword alert system with automatic 30s slowmode and 5m timers",
			"Real-time server resource cache for dynamic roles and channels",
		},
	},
}

// FormatSummary returns a concise formatted markdown string of the current release highlights.
func FormatSummary() string {
	if len(History) == 0 {
		return fmt.Sprintf("**Version:** `%s`", CurrentVersion)
	}
	latest := History[0]
	var b strings.Builder
	b.WriteString(fmt.Sprintf("**Current Version:** `%s` (%s)\n", latest.Version, latest.Date))
	b.WriteString(fmt.Sprintf("**Source Code:** [nikorasukyasuta/Syn](%s)\n\n", GitRepositoryURL))
	b.WriteString("**What's New in this Release:**\n")
	for _, change := range latest.Changes {
		b.WriteString(fmt.Sprintf("• %s\n", change))
	}
	return b.String()
}
