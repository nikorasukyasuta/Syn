package quote

import (
	"github.com/bwmarrin/discordgo"
)

// QuoteVoteButtonPrefix is the custom ID prefix for the interactive community vote button.
const QuoteVoteButtonPrefix = "btn_quote_vote:"

// QuoteMessageCommandDefinition returns the Message Context Menu application command definition.
// Note: Per Discord API constraints, MessageApplicationCommand MUST have Description: "".
func QuoteMessageCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false
	return &discordgo.ApplicationCommand{
		Name:         "Quote to Hall of Fame",
		Type:         discordgo.MessageApplicationCommand,
		Description:  "",
		DMPermission: &dmPermission,
	}
}

// QuoteCommandDefinition returns the /quote slash command specification.
func QuoteCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "quote",
		Description:  "Submit and vote on questionable quotes for the Quote Hall of Fame",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "voice",
				Description: "Submit a questionable out-of-context quote uttered on a voice call",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "speaker",
						Description: "The member who uttered the questionable quote",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
					{
						Name:        "quote",
						Description: "The quote uttered (out of context)",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "context",
						Description: "Optional funny/spicy context notes (e.g. 'during gaming night', 'at 3 AM')",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "message",
				Description: "Submit a questionable text quote via message link or message ID",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "link",
						Description: "Discord message link or message ID to quote",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
					{
						Name:        "context",
						Description: "Optional context notes",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
			{
				Name:        "leaderboard",
				Description: "View the top questionable quotes and vote counts for this week",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "status",
				Description: "View the current bot custom status and active winning quote of the week",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "setup",
				Description: "[Staff Only] Provision or set the Quote Hall of Fame channel",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Existing text channel to use (omit to auto-create #🏆-questionable-quotes)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
						},
						Required: false,
					},
				},
			},
			{
				Name:        "rollover",
				Description: "[Staff Only] Trigger weekly calculation to crown the winning quote",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
			{
				Name:        "set-winner",
				Description: "[Staff Only] Manually set a quote as active winner",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "quote_id",
						Description: "The ID of the quote to crown as active winner",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    true,
					},
				},
			},
		},
	}
}

