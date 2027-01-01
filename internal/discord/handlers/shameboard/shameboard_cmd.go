package shameboard

import "github.com/bwmarrin/discordgo"

const (
	// ShameApologyButtonPrefix prefixes the button allowing ONLY the shamed member to post/edit an apology.
	ShameApologyButtonPrefix = "btn_shame_apology:"
	// ShameRemoveApologyButtonPrefix prefixes the button allowing moderators/admins to remove a non-contrite apology.
	ShameRemoveApologyButtonPrefix = "btn_shame_remove:"
	// ShameApologyModalPrefix prefixes the modal submitted by the shamed member.
	ShameApologyModalPrefix = "modal_shame_apology:"
	// ShameRemoveApologyModalPrefix prefixes the modal submitted by a moderator/admin removing an apology.
	ShameRemoveApologyModalPrefix = "modal_shame_remove:"

	// ShameApologyInputID is the TextInput CustomID for the member's apology text.
	ShameApologyInputID = "shame_apology_text"
	// ShameRemoveReasonInputID is the TextInput CustomID for the moderator's removal reason.
	ShameRemoveReasonInputID = "shame_remove_reason"
)

// ShameBoardCommandDefinition returns the Discord slash command schema for /shameboard (Staff Only).
// DefaultMemberPermissions is left nil so non-Administrator Server Staff roles can invoke it;
// access is enforced by the Bot's Server Staff RBAC middleware and handler checks.
func ShameBoardCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "shameboard",
		Description:  "[Staff Only] Configure and view the server Shame Board for moderation transparency",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "setup",
				Description: "Set the channel where official warnings are posted to the Shame Board",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Text channel to use as the Shame Board (defaults to current channel)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
						Required: false,
					},
				},
			},
			{
				Name:        "status",
				Description: "View the configured Shame Board channel and apology statistics",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
			},
		},
	}
}
