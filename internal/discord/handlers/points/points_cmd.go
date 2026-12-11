package points

import (
	"fmt"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

const (
	PointsMyProfileButtonID   = "btn_points_me"
	PointsHowToEarnButtonID   = "btn_points_earn"
	PointsLeaderboardButtonID = "btn_points_leaderboard"
)

// PointsCommandDefinition returns the public /points slash command specification.
func PointsCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "points",
		Description:  "View your Kink Utopia Community Points, how to earn points, and community leaderboard",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "me",
				Description: "View your (or another member's) Community Points, Level progress, and recent history",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Optional member to inspect (defaults to yourself)",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
				},
			},
			{
				Name:        "earn",
				Description: "View the rich guide on how to earn Community Points and maintain level perks",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "leaderboard",
				Description: "View the Kink Utopia Community Points & Level Leaderboard",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "guide",
				Description: "View the Kink Utopia Community Points & Level System overview",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
		},
	}
}

// PointsStaffCommandDefinition returns the Server Staff-only /points-staff slash command specification.
func PointsStaffCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPermission := false

	var activityChoices []*discordgo.ApplicationCommandOptionChoice
	for _, act := range domain.AllPointActivities {
		if !act.StaffAwarded {
			continue
		}
		activityChoices = append(activityChoices, &discordgo.ApplicationCommandOptionChoice{
			Name:  fmt.Sprintf("%s %s (%s pts)", act.Emoji, act.Label, act.DisplayPoints),
			Value: act.Key,
		})
	}

	minExceptional := float64(10)
	maxExceptional := float64(25)

	return &discordgo.ApplicationCommand{
		Name:                     "points-staff",
		Description:              "[Staff Only] Award or adjust Kink Utopia Community Points, view audit logs, and setup guide channel",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "award",
				Description: "[Staff Only] Award Community Points to a member for an official Kink Utopia activity",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "The member receiving points",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
					{
						Name:        "activity",
						Description: "The community activity completed",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
						Choices:     activityChoices,
					},
					{
						Name:        "points",
						Description: "Optional custom points (10–25 for Exceptional Community Contribution)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						Required:    false,
						MinValue:    &minExceptional,
						MaxValue:    maxExceptional,
					},
					{
						Name:        "note",
						Description: "Optional context note recorded in the points audit log",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "adjust",
				Description: "[Staff Only] Manually add or remove points following staff review (logged in audit history)",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "The member whose points are being adjusted",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
					{
						Name:        "amount",
						Description: "Points to add (positive) or remove (negative, e.g. -20)",
						Type:        discordgo.ApplicationCommandOptionInteger,
						Required:    true,
					},
					{
						Name:        "reason",
						Description: "Reason for the point adjustment (required for audit log)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
				},
			},
			{
				Name:        "audit",
				Description: "[Staff Only] View the Community Points audit log and transaction history",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "member",
						Description: "Optional member to filter audit logs by",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
				},
			},
			{
				Name:        "setup",
				Description: "[Staff Only] Post/update the Community Points & Level guide channel and sync Level 1–4 roles",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Channel where the Community Points & Level System guide is posted",
						Type:        discordgo.ApplicationCommandOptionChannel,
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
					},
					{
						Name:        "log_channel",
						Description: "Optional channel where real-time Community Points audit logs are posted",
						Type:        discordgo.ApplicationCommandOptionChannel,
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
						},
					},
					{
						Name:        "create_roles",
						Description: "Automatically create any missing Level 1–4 Discord roles if they do not exist yet",
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Required:    false,
					},
				},
			},
			{
				Name:        "nsfw-channel",
				Description: "[Staff Only] Mark a channel as an 18+ NSFW/Gallery channel locked behind Level 2 (The Socialite)",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Target channel to lock/unlock (defaults to the current channel)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
							discordgo.ChannelTypeGuildForum,
						},
					},
					{
						Name:        "action",
						Description: "Lock behind Level 2 + 18+ NSFW or unlock (defaults to lock)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
						Choices: []*discordgo.ApplicationCommandOptionChoice{
							{
								Name:  "🔞 Lock as NSFW/Gallery Channel (Level 2 — The Socialite)",
								Value: "lock",
							},
							{
								Name:  "🔓 Remove Level 2 Lock",
								Value: "unlock",
							},
							{
								Name:  "🔍 Inspect Channel Status",
								Value: "status",
							},
						},
					},
				},
			},
			{
				Name:        "sweep-inactive",
				Description: "[Staff Only] Run the 14-day inactivity sweep to temporarily pause Level 2–4 perks for inactive users",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "post-earn",
				Description: "[Staff Only] Post the standalone rich 'How to Earn Community Points' embed to a channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Channel to post the embed in (defaults to the current channel)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
					},
				},
			},
		},
	}
}

// NSFWChannelCommandDefinition returns the dedicated Server Staff-only /nsfw-channel slash command
// for marking channels as 18+ NSFW/Gallery channels locked behind Level 2 (The Socialite).
func NSFWChannelCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPermission := false

	targetChannelOption := &discordgo.ApplicationCommandOption{
		Name:        "channel",
		Description: "Target channel (defaults to the current channel)",
		Type:        discordgo.ApplicationCommandOptionChannel,
		Required:    false,
		ChannelTypes: []discordgo.ChannelType{
			discordgo.ChannelTypeGuildText,
			discordgo.ChannelTypeGuildNews,
			discordgo.ChannelTypeGuildForum,
		},
	}

	return &discordgo.ApplicationCommand{
		Name:                     "nsfw-channel",
		Description:              "[Staff Only] Mark or manage 18+ NSFW & gallery channels locked behind Level 2 (The Socialite)",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "lock",
				Description: "[Staff Only] Mark a channel as an 18+ NSFW/Gallery channel locked behind Level 2 (The Socialite)",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options:     []*discordgo.ApplicationCommandOption{targetChannelOption},
			},
			{
				Name:        "unlock",
				Description: "[Staff Only] Remove the Level 2 NSFW/Gallery lock from a channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options:     []*discordgo.ApplicationCommandOption{targetChannelOption},
			},
			{
				Name:        "status",
				Description: "[Staff Only] Check whether a channel is marked as an NSFW/Gallery channel locked behind Level 2",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options:     []*discordgo.ApplicationCommandOption{targetChannelOption},
			},
		},
	}
}
