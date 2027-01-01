package shameboard

import (
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// BuildShamePostEmbed builds the public Shame Board embed for a recorded warning.
func BuildShamePostEmbed(entry *domain.ShameBoardEntry) *discordgo.MessageEmbed {
	if entry == nil {
		return &discordgo.MessageEmbed{
			Title: "🔔 Shame Board",
			Color: 0xE74C3C,
		}
	}

	warnNum := entry.WarningCount
	if warnNum < 1 {
		warnNum = 1
	}

	hasApology := strings.TrimSpace(entry.ApologyText) != ""
	color := 0xE74C3C // Crimson red (unaddressed or apology removed)
	if hasApology {
		color = 0xE67E22 // Warm amber once an apology has been submitted
	}

	infraction := strings.TrimSpace(entry.Reason)
	if infraction == "" {
		infraction = "No reason provided."
	}
	infraction = truncateRunes(infraction, 1000)

	fields := []*discordgo.MessageEmbedField{
		{
			Name:   "👤 Warned Member",
			Value:  fmt.Sprintf("<@%s>", entry.UserID),
			Inline: true,
		},
		{
			Name:   "🛡️ Warned By",
			Value:  fmt.Sprintf("<@%s>", entry.AdminID),
			Inline: true,
		},
		{
			Name:   "🔢 Warning Count",
			Value:  fmt.Sprintf("`#%d`", warnNum),
			Inline: true,
		},
		{
			Name:   "⚖️ Infraction",
			Value:  infraction,
			Inline: false,
		},
	}

	if rule := strings.TrimSpace(entry.RuleMatched); rule != "" {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "📜 Rule / Policy",
			Value:  fmt.Sprintf("`%s`", truncateRunes(rule, 200)),
			Inline: true,
		})
	}

	snippet := strings.TrimSpace(entry.MessageSnippet)
	if snippet != "" && snippet != strings.TrimSpace(entry.Reason) && snippet != "(message content unavailable)" {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "💬 Incident Context",
			Value:  fmt.Sprintf("> %s", truncateRunes(snippet, 500)),
			Inline: false,
		})
	}

	// Apology / Moderation Review section
	switch {
	case hasApology:
		apologyVal := formatBlockquote(truncateRunes(strings.TrimSpace(entry.ApologyText), 900))
		if entry.ApologyAt != nil {
			apologyVal += fmt.Sprintf("\n— <@%s> • <t:%d:R>", entry.UserID, entry.ApologyAt.Unix())
		} else {
			apologyVal += fmt.Sprintf("\n— <@%s>", entry.UserID)
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "📝 Apology / Response",
			Value:  apologyVal,
			Inline: false,
		})

	case strings.TrimSpace(entry.ApologyRemovedBy) != "":
		reason := strings.TrimSpace(entry.ApologyRemovedReason)
		if reason == "" {
			reason = domain.DefaultApologyRemovalReason
		}
		removedLine := fmt.Sprintf("Removed by <@%s>", entry.ApologyRemovedBy)
		if entry.ApologyRemovedAt != nil {
			removedLine += fmt.Sprintf(" • <t:%d:R>", entry.ApologyRemovedAt.Unix())
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name: "🚫 Apology Removed by Moderation",
			Value: fmt.Sprintf(
				"%s\n**Reason:** %s\n*Only <@%s> may submit a new, sincere apology using the button below.*",
				removedLine,
				truncateRunes(reason, 300),
				entry.UserID,
			),
			Inline: false,
		})

	default:
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "📝 Member Response",
			Value:  fmt.Sprintf("*No apology posted yet. Only <@%s> can use the button below to respond.*", entry.UserID),
			Inline: false,
		})
	}

	ts := entry.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("🔔 Shame Board • Warning #%d", warnNum),
		Description: "Published for server-wide moderation transparency.",
		Color:       color,
		Fields:      fields,
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • Shame Board • Entry %s", shortEntryID(entry.ID)),
		},
		Timestamp: ts.UTC().Format(time.RFC3339),
	}
}

// BuildShamePostComponents constructs the action row buttons for a Shame Board post:
// 1. Apology / Edit Apology button (usable ONLY by the warned member).
// 2. Remove Apology button (usable ONLY by moderators/admins when an apology is present).
func BuildShamePostComponents(entry *domain.ShameBoardEntry) []discordgo.MessageComponent {
	if entry == nil || entry.ID == "" {
		return nil
	}

	hasApology := strings.TrimSpace(entry.ApologyText) != ""

	apologyLabel := "Submit Apology"
	apologyEmoji := "📝"
	apologyStyle := discordgo.PrimaryButton
	if hasApology {
		apologyLabel = "Edit Apology"
		apologyEmoji = "✏️"
		apologyStyle = discordgo.SecondaryButton
	}

	return []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    apologyLabel,
					Style:    apologyStyle,
					CustomID: ShameApologyButtonPrefix + entry.ID,
					Emoji:    &discordgo.ComponentEmoji{Name: apologyEmoji},
				},
				discordgo.Button{
					Label:    "Remove Apology",
					Style:    discordgo.DangerButton,
					CustomID: ShameRemoveApologyButtonPrefix + entry.ID,
					Emoji:    &discordgo.ComponentEmoji{Name: "🗑️"},
					Disabled: !hasApology,
				},
			},
		},
	}
}

// BuildApologyModal builds the Discord modal where the shamed user writes their apology.
func BuildApologyModal(entry *domain.ShameBoardEntry) *discordgo.InteractionResponseData {
	title := "Submit Your Apology"
	if strings.TrimSpace(entry.ApologyText) != "" {
		title = "Edit Your Apology"
	}

	return &discordgo.InteractionResponseData{
		CustomID: ShameApologyModalPrefix + entry.ID,
		Title:    title,
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{
				Components: []discordgo.MessageComponent{
					discordgo.TextInput{
						CustomID:    ShameApologyInputID,
						Label:       "Your Apology / Response",
						Style:       discordgo.TextInputParagraph,
						Placeholder: "Write a sincere apology or response to this warning...",
						Value:       entry.ApologyText,
						Required:    true,
						MinLength:   5,
						MaxLength:   domain.MaxShameApologyLength,
					},
				},
			},
		},
	}
}

// BuildRemoveApologyModal builds the moderator/admin confirmation modal for removing a non-contrite apology.
func BuildRemoveApologyModal(entry *domain.ShameBoardEntry) *discordgo.InteractionResponseData {
	return &discordgo.InteractionResponseData{
		CustomID: ShameRemoveApologyModalPrefix + entry.ID,
		Title:    "Remove Non-Contrite Apology",
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{
				Components: []discordgo.MessageComponent{
					discordgo.TextInput{
						CustomID:    ShameRemoveReasonInputID,
						Label:       "Removal Reason (Optional)",
						Style:       discordgo.TextInputParagraph,
						Placeholder: "Leave blank to default to: Apology was not contrite",
						Required:    false,
						MaxLength:   300,
					},
				},
			},
		},
	}
}

// BuildShameStatusEmbed builds the staff status overview embed for /shameboard status.
func BuildShameStatusEmbed(channelID string, stats *domain.ShameBoardStats) *discordgo.MessageEmbed {
	channelDisplay := "⚠️ Not configured (run `/shameboard setup`)"
	color := 0xF39C12
	if channelID != "" {
		channelDisplay = fmt.Sprintf("<#%s>", channelID)
		color = 0x2ECC71
	}

	if stats == nil {
		stats = &domain.ShameBoardStats{}
	}

	return &discordgo.MessageEmbed{
		Title:       "🔔 Shame Board Status",
		Description: "Server-wide warning transparency configuration and activity.",
		Color:       color,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Configured Channel",
				Value:  channelDisplay,
				Inline: false,
			},
			{
				Name:   "Total Posts",
				Value:  fmt.Sprintf("`%d`", stats.TotalEntries),
				Inline: true,
			},
			{
				Name:   "Active Apologies",
				Value:  fmt.Sprintf("`%d`", stats.ActiveApologies),
				Inline: true,
			},
			{
				Name:   "Removed Apologies",
				Value:  fmt.Sprintf("`%d`", stats.RemovedApologies),
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Moderation Transparency Suite",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func formatBlockquote(s string) string {
	lines := strings.Split(s, "\n")
	for idx, line := range lines {
		lines[idx] = "> " + line
	}
	return strings.Join(lines, "\n")
}

func shortEntryID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	if id == "" {
		return "pending"
	}
	return id
}
