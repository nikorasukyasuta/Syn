package spoiler_ttl

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/service"
)

// attachmentFlagIsSpoiler is Discord's API v10 attachment bitflag (1 << 3) indicating a spoilered attachment.
const attachmentFlagIsSpoiler discordgo.MessageAttachmentFlags = 1 << 3

func (h *SpoilerTTLHandler) buildPromptView(
	guildID, userID string,
	draft spoilerTTLDraft,
	isAdmin bool,
	statusNotice string,
) (*discordgo.MessageEmbed, []discordgo.MessageComponent) {
	activeStatus := "Not Configured (Spoilered photos stay until manually deleted)"
	if activeTTL, ok := h.svc.GetUserTTL(guildID, userID); ok && activeTTL > 0 {
		activeStatus = fmt.Sprintf("✅ Active — **%s**", service.FormatSpoilerTTL(activeTTL))
	}

	selectedDur := draft.Duration()
	selectedSummary := service.FormatSpoilerTTL(selectedDur)
	validationErr := service.ValidateSpoilerTTLForUser(selectedDur, isAdmin)
	minShortLabel := "30m"
	minDisplayLabel := "`30 minutes`"
	if isAdmin {
		minShortLabel = "1m"
		minDisplayLabel = "`1 minute` *(Admin override; 30 minutes for members)*"
	}
	if validationErr != nil {
		selectedSummary = fmt.Sprintf("%s *(Out of range: must be %s – 14d)*", selectedSummary, minShortLabel)
	}

	desc := "Choose how long your **spoilered NSFW photos** remain on the server before being automatically deleted.\n\n" +
		"• **Minimum Time Limit:** " + minDisplayLabel + "\n" +
		"• **Maximum Time Limit:** `14 days`\n\n" +
		"Select **Days**, **Hours**, and **Minutes** from the dropdown menus below, then click the green **Confirm Spoilered Photo Time Limit** button."
	if statusNotice != "" {
		desc += "\n\n" + statusNotice
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🔒 Privacy Mode • Spoilered Photo Auto-Delete Timer",
		Description: desc,
		Color:       0x5865F2,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Selected Time Limit (Draft)",
				Value:  selectedSummary,
				Inline: true,
			},
			{
				Name:   "Current Saved Setting",
				Value:  activeStatus,
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Applies automatically to all spoilered photos you upload across the server",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	// Build Days options (0..14 -> 15 options)
	dayOptions := make([]discordgo.SelectMenuOption, 0, 15)
	for d := 0; d <= 14; d++ {
		label := fmt.Sprintf("%d days", d)
		if d == 1 {
			label = "1 day"
		}
		dayOptions = append(dayOptions, discordgo.SelectMenuOption{
			Label:   label,
			Value:   strconv.Itoa(d),
			Default: d == draft.Days,
		})
	}

	// Build Hours options (0..23 -> 24 options)
	hourOptions := make([]discordgo.SelectMenuOption, 0, 24)
	for hr := 0; hr <= 23; hr++ {
		label := fmt.Sprintf("%d hours", hr)
		if hr == 1 {
			label = "1 hour"
		}
		hourOptions = append(hourOptions, discordgo.SelectMenuOption{
			Label:   label,
			Value:   strconv.Itoa(hr),
			Default: hr == draft.Hours,
		})
	}

	// Build Minutes options (up to 25 options per Discord SelectMenu constraint; dynamically includes draft.Minutes)
	minuteValues := []int{0, 1, 2, 3, 4, 5, 10, 15, 20, 25, 30, 35, 40, 45, 50, 55}
	hasDraftMin := false
	for _, m := range minuteValues {
		if m == draft.Minutes {
			hasDraftMin = true
			break
		}
	}
	if !hasDraftMin && draft.Minutes >= 0 && draft.Minutes <= 59 {
		minuteValues = append(minuteValues, draft.Minutes)
		sort.Ints(minuteValues)
	}

	minuteOptions := make([]discordgo.SelectMenuOption, 0, len(minuteValues))
	for _, m := range minuteValues {
		label := fmt.Sprintf("%d minutes", m)
		if m == 1 {
			label = "1 minute"
		}
		minuteOptions = append(minuteOptions, discordgo.SelectMenuOption{
			Label:   label,
			Value:   strconv.Itoa(m),
			Default: m == draft.Minutes,
		})
	}

	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.SelectMenu{
					CustomID:    SelectSpoilerTTLDaysCustomID,
					Placeholder: "Select Days (0 - 14 days)",
					Options:     dayOptions,
				},
			},
		},
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.SelectMenu{
					CustomID:    SelectSpoilerTTLHoursCustomID,
					Placeholder: "Select Hours (0 - 23 hours)",
					Options:     hourOptions,
				},
			},
		},
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.SelectMenu{
					CustomID:    SelectSpoilerTTLMinutesCustomID,
					Placeholder: "Select Minutes (0 - 59 minutes)",
					Options:     minuteOptions,
				},
			},
		},
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    "Confirm Spoilered Photo Time Limit",
					Style:    discordgo.SuccessButton,
					CustomID: BtnSpoilerTTLConfirmCustomID,
					Emoji: &discordgo.ComponentEmoji{
						Name: "✅",
					},
				},
				discordgo.Button{
					Label:    "Disable Auto-Delete",
					Style:    discordgo.SecondaryButton,
					CustomID: BtnSpoilerTTLDisableCustomID,
				},
			},
		},
	}

	return embed, components
}

// IsSpoilerPhotoAttachment checks whether a Discord message attachment is a spoilered photo/image/media file.
func IsSpoilerPhotoAttachment(att *discordgo.MessageAttachment) bool {
	if att == nil {
		return false
	}
	isMedia := common.IsPhotoAttachment(att) || (att.Width > 0 && att.Height > 0) ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(att.ContentType)), "video/")
	if !isMedia {
		return false
	}
	if (att.Flags & attachmentFlagIsSpoiler) != 0 {
		return true
	}
	upperName := strings.ToUpper(strings.TrimSpace(att.Filename))
	if strings.HasPrefix(upperName, "SPOILER_") || strings.Contains(upperName, "SPOILER_") {
		return true
	}
	if strings.Contains(strings.ToUpper(att.URL), "/SPOILER_") || strings.Contains(strings.ToUpper(att.ProxyURL), "/SPOILER_") {
		return true
	}
	return false
}

// HasSpoilerPhotoAttachment returns true if the attachment slice contains at least one spoilered photo attachment.
func HasSpoilerPhotoAttachment(attachments []*discordgo.MessageAttachment) bool {
	for _, att := range attachments {
		if IsSpoilerPhotoAttachment(att) {
			return true
		}
	}
	return false
}

// HasSpoilerPhotoMessage checks whether a Discord message contains a spoilered photo attachment,
// a forwarded spoilered photo snapshot, or a spoiler-tagged (||...||) image embed/link.
func HasSpoilerPhotoMessage(msg *discordgo.Message) bool {
	if msg == nil {
		return false
	}
	if HasSpoilerPhotoAttachment(msg.Attachments) {
		return true
	}
	for _, snap := range msg.MessageSnapshots {
		if snap.Message != nil && HasSpoilerPhotoAttachment(snap.Message.Attachments) {
			return true
		}
	}
	// Check if message content wraps an image URL or image embed in Discord spoiler bars ||...||
	if strings.Count(msg.Content, "||") >= 2 {
		for _, emb := range msg.Embeds {
			if emb == nil {
				continue
			}
			if emb.Image != nil || emb.Thumbnail != nil || emb.Video != nil ||
				strings.EqualFold(string(emb.Type), "image") || strings.EqualFold(string(emb.Type), "gifv") {
				return true
			}
		}
		lowerContent := strings.ToLower(msg.Content)
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".avif"} {
			if strings.Contains(lowerContent, ext) && strings.Contains(lowerContent, "http") {
				return true
			}
		}
	}
	return false
}

