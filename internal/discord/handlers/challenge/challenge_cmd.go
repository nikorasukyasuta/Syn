package challenge

import "github.com/bwmarrin/discordgo"

const (
	// ChallengeApproveButtonPrefix prefixes the green Staff-only Approve button on challenge submissions.
	ChallengeApproveButtonPrefix = "btn_challenge_approve:"
	// ChallengeDenyButtonPrefix prefixes the red Staff-only Deny button on challenge submissions.
	ChallengeDenyButtonPrefix = "btn_challenge_deny:"
	// ChallengeDenyModalPrefix prefixes the Staff denial reason modal.
	ChallengeDenyModalPrefix = "modal_challenge_deny:"
	// ChallengeDenyReasonInputID is the TextInput CustomID for the optional denial reason.
	ChallengeDenyReasonInputID = "challenge_deny_reason"
)

// ChallengeCommandDefinition returns the public /challenge slash command for all members.
func ChallengeCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "challenge",
		Description:  "View your Tasking Challenge 31-day progress and the community leaderboard",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "progress",
				Description: "View your (or another member's) day-by-day completion progress",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Optional member to inspect (defaults to you)",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
				},
			},
			{
				Name:        "leaderboard",
				Description: "View top participants in the active Tasking Challenge",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
		},
	}
}

// ChallengeStaffCommandDefinition returns the Staff-only /challenge-staff command suite.
// DefaultMemberPermissions is left nil so non-Administrator Server Staff can invoke it;
// access is enforced by the Bot's Server Staff RBAC middleware and handler checks.
func ChallengeStaffCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false
	minDay := 1.0
	maxDay := 60.0

	return &discordgo.ApplicationCommand{
		Name:         "challenge-staff",
		Description:  "[Staff Only] Setup, schedule, manage photos, and review the Tasking Challenge",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "setup",
				Description: "Setup the challenge in the 'january-challange' Forum (auto-created if missing) and pin the guide",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "completion_role",
						Description: "Completion role (defaults to finding or creating 'Utopia Ascendant')",
						Type:        discordgo.ApplicationCommandOptionRole,
						Required:    false,
					},
					{
						Name:        "forum_channel",
						Description: "Forum channel to use (defaults to finding or creating 'january-challange')",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildForum,
						},
						Required: false,
					},
					{
						Name:        "title",
						Description: "Challenge display title (defaults to 'January Tasking Challenge')",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
					{
						Name:        "code_prefix",
						Description: "Simple daily code prefix (defaults to 'JAN' -> JAN01..JAN31)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
					{
						Name:        "assets_dir",
						Description: "Optional server folder path for day photos (defaults to assets/challenges/<slug>)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
					{
						Name:        "total_days",
						Description: "Total challenge days (defaults to 31)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						MinValue:    &minDay,
						MaxValue:    maxDay,
						Required:    false,
					},
					{
						Name:        "prompts_channel",
						Description: "Optional override for separate Daily Prompts text/forum channel",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildForum,
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
						Required: false,
					},
					{
						Name:        "submissions_channel",
						Description: "Submissions channel (defaults to finding or creating 'Challenge Zone')",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildForum,
							discordgo.ChannelTypeGuildPublicThread,
						},
						Required: false,
					},
				},
			},
			{
				Name:        "start",
				Description: "Set the daily post time & timezone and start the Tasking Challenge schedule",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "post_time",
						Description: "Daily post time (e.g. '12:00', '09:00', or '6:30 PM')",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "timezone",
						Description: "Timezone (e.g. 'EST', 'CST', 'PST', 'UTC', or 'America/New_York')",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "post_day1_now",
						Description: "Post Day 1 immediately right now (default: false, waits for scheduled time)",
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Required:    false,
					},
				},
			},
			{
				Name:        "set-day",
				Description: "Upload a day's photo to the server folder or customize its title/code",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "day",
						Description: "Challenge day number (1–31)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						MinValue:    &minDay,
						MaxValue:    maxDay,
						Required:    true,
					},
					{
						Name:        "image",
						Description: "Photo outlining this day's task (saved into the server challenge folder)",
						Type:        discordgo.ApplicationCommandOptionAttachment,
						Required:    false,
					},
					{
						Name:        "title",
						Description: "Optional short title for this day's task",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
					{
						Name:        "description",
						Description: "Optional extra text or instructions for this day's embed",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
					{
						Name:        "code",
						Description: "Optional custom simple code for this day (defaults to JAN01..JAN31)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "post-now",
				Description: "Immediately post the next unposted day (or a specific day) to the prompts channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "day",
						Description: "Optional specific day number to post now (defaults to next unposted day)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						MinValue:    &minDay,
						MaxValue:    maxDay,
						Required:    false,
					},
					{
						Name:        "repost",
						Description: "Set true to delete & repost an already-posted day (e.g. after fixing its photo)",
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Required:    false,
					},
				},
			},
			{
				Name:        "repost",
				Description: "Delete an already-posted day prompt and repost it fresh with its discovered photo",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "day",
						Description: "Challenge day number to repost (e.g. 1)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						MinValue:    &minDay,
						MaxValue:    maxDay,
						Required:    true,
					},
					{
						Name:        "delete_previous",
						Description: "Delete the previous Day post/thread first (default: true)",
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Required:    false,
					},
				},
			},
			{
				Name:        "post-guide",
				Description: "Post or refresh the How-to-Participate & Points Guide at the top of the prompts channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "sync-photos",
				Description: "Re-scan the server challenge folder for newly added day photos",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "pending",
				Description: "List all unreviewed challenge submissions with jump links",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "grant-day",
				Description: "Manually approve a day for a member (+5 pts and 31/31 completion check)",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Member to credit",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
					{
						Name:        "day",
						Description: "Challenge day number to mark complete (1–31)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						MinValue:    &minDay,
						MaxValue:    maxDay,
						Required:    true,
					},
					{
						Name:        "note",
						Description: "Optional staff note for the audit log",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "status",
				Description: "Inspect challenge channels, schedule, photo readiness, and pending reviews",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
		},
	}
}

// ChallengeAdminCommandDefinition returns the Administrator-only /challenge-admin command
// used to enable catch-up submissions for previous unlocked days and adjust window/pause state.
func ChallengeAdminCommandDefinition() *discordgo.ApplicationCommand {
	adminPerm := int64(discordgo.PermissionAdministrator)
	dmPermission := false
	minWin := 1.0
	maxWin := 60.0

	return &discordgo.ApplicationCommand{
		Name:                     "challenge-admin",
		Description:              "[Admin Only] Toggle catch-up for earlier unlocked days and manage challenge schedule",
		DefaultMemberPermissions: &adminPerm,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "catchup",
				Description: "Enable or disable submitting for ANY previously unlocked challenge day",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "enabled",
						Description: "true = allow submitting any previous unlocked day; false = enforce rolling window",
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Required:    true,
					},
				},
			},
			{
				Name:        "window",
				Description: "Set the rolling submission window in days when catch-up is off (default: 2)",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "days",
						Description: "Number of days a daily task stays open for submissions (default: 2)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						MinValue:    &minWin,
						MaxValue:    maxWin,
						Required:    true,
					},
				},
			},
			{
				Name:        "pause",
				Description: "Pause scheduled automatic daily prompt posts",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "resume",
				Description: "Resume scheduled automatic daily prompt posts",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
		},
	}
}
