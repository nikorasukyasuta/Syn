package common

import (
	"regexp"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// DefaultTicketHubChannelName is the default channel name created inside the Ticket category
// where users interact with the Ticket Creation Hub panel.
const DefaultTicketHubChannelName = "ticket-creation"

// RespondEphemeral sends an ephemeral message in response to an interaction,
// falling back to a followup message if the interaction was already responded to.
func RespondEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, message string) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Content: message,
			Flags:   discordgo.MessageFlagsEphemeral,
		},
	})
	if err != nil {
		_, _ = s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Content: message,
			Flags:   discordgo.MessageFlagsEphemeral,
		})
	}
}

// ResolveTargetUser extracts the target user from slash command options, checking resolved data first.
func ResolveTargetUser(
	s *discordgo.Session,
	data discordgo.ApplicationCommandInteractionData,
	opt *discordgo.ApplicationCommandInteractionDataOption,
) *discordgo.User {
	if opt == nil {
		return nil
	}
	if userID, ok := opt.Value.(string); ok && userID != "" {
		if data.Resolved != nil && data.Resolved.Users != nil {
			if u, exists := data.Resolved.Users[userID]; exists && u != nil {
				return u
			}
		}
	}
	return opt.UserValue(s)
}

// ResolveTargetChannel extracts the target channel from slash command options, checking resolved data first.
func ResolveTargetChannel(
	s *discordgo.Session,
	data discordgo.ApplicationCommandInteractionData,
	opt *discordgo.ApplicationCommandInteractionDataOption,
) *discordgo.Channel {
	if opt == nil {
		return nil
	}
	if chID, ok := opt.Value.(string); ok && chID != "" {
		if data.Resolved != nil && data.Resolved.Channels != nil {
			if ch, exists := data.Resolved.Channels[chID]; exists && ch != nil {
				return ch
			}
		}
	}
	return opt.ChannelValue(s)
}

// ChannelNameSanitizer is the regex used to sanitize Discord channel names.
var ChannelNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9\-]`)

// SanitizeChannelName strips invalid characters from channel names.
func SanitizeChannelName(name string) string {
	return ChannelNameSanitizer.ReplaceAllString(name, "")
}

// ExtractModalInputs extracts text input values from a modal interaction's components.
func ExtractModalInputs(components []discordgo.MessageComponent) map[string]string {
	inputs := make(map[string]string)
	for _, c := range components {
		var rowComponents []discordgo.MessageComponent
		switch row := c.(type) {
		case *discordgo.ActionsRow:
			rowComponents = row.Components
		case discordgo.ActionsRow:
			rowComponents = row.Components
		}
		for _, rc := range rowComponents {
			switch input := rc.(type) {
			case *discordgo.TextInput:
				inputs[input.CustomID] = input.Value
			case discordgo.TextInput:
				inputs[input.CustomID] = input.Value
			}
		}
	}
	return inputs
}

// OptionsToMap maps Discord application command options by their names.
func OptionsToMap(opts []*discordgo.ApplicationCommandInteractionDataOption) map[string]*discordgo.ApplicationCommandInteractionDataOption {
	m := make(map[string]*discordgo.ApplicationCommandInteractionDataOption, len(opts))
	for _, o := range opts {
		m[o.Name] = o
	}
	return m
}

// NormalizeDMRoleName normalizes a Discord role name for DM preference comparison
// (e.g. "DM's Open" -> "dms open", "Ask To DM" -> "ask to dm", "DM’s Closed" -> "dms closed").
func NormalizeDMRoleName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.NewReplacer("'", "", "’", "", "`", "", "-", " ", "_", " ").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// IsDMPreferenceRoleName returns true if the role name represents any of the three DM preference roles:
// "Ask To DM", "DM's Open", or "DM's Closed".
func IsDMPreferenceRoleName(raw string) bool {
	norm := NormalizeDMRoleName(raw)
	switch norm {
	case "ask to dm", "ask to dms", "ask before dm",
		"dms open", "dm open", "open dms",
		"dms closed", "dm closed", "closed dms":
		return true
	default:
		return false
	}
}

// IsPhotoAttachment checks whether a Discord message attachment is an image/photo file.
func IsPhotoAttachment(att *discordgo.MessageAttachment) bool {
	if att == nil {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(att.ContentType))
	if strings.HasPrefix(ct, "image/") {
		return true
	}
	cleanName := strings.ToLower(strings.TrimPrefix(att.Filename, "SPOILER_"))
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".heic", ".avif"} {
		if strings.HasSuffix(cleanName, ext) {
			return true
		}
	}
	return false
}
