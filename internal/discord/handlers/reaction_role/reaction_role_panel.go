package reaction_role

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
	"syn/internal/storage"
)

const defaultPanelColor = 0x9B59B6 // Deep Purple

// handleCreatePanel reads the local EC2 image files and uploads them inside the Discord Embed via attachment://.
func (h *ReactionRoleHandler) handleCreatePanel(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	optMap := optionsToMap(opts)
	title := strings.TrimSpace(optMap["title"].StringValue())
	intro := strings.TrimSpace(optMap["intro"].StringValue())

	targetChannelID := i.ChannelID
	if chOpt, ok := optMap["channel"]; ok && chOpt.ChannelValue(s) != nil {
		targetChannelID = chOpt.ChannelValue(s).ID
	}

	// Verify bot permissions in the target channel
	if missing := h.checkChannelPermissions(s, targetChannelID); len(missing) > 0 {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Bot is missing required permission(s) in <#%s>: `%s`. Please update Discord channel permissions before posting the panel.", targetChannelID, strings.Join(missing, ", ")))
		return
	}

	var bannerFile, thumbFile string
	if bOpt, ok := optMap["banner_file"]; ok {
		bannerFile = strings.TrimSpace(bOpt.StringValue())
	}
	if tOpt, ok := optMap["thumbnail_file"]; ok {
		thumbFile = strings.TrimSpace(tOpt.StringValue())
	}

	colorVal := defaultPanelColor
	if cOpt, ok := optMap["color_hex"]; ok {
		if parsed, err := parseHexColor(cOpt.StringValue()); err == nil {
			colorVal = parsed
		}
	}

	// 1. Validate & load the image streams from the confined EC2 directory
	bannerAsset, thumbAsset, err := h.svc.LoadPanelAssets(ctx, i.Member.User.ID, i.Member.Roles, bannerFile, thumbFile)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ EC2 Image Error: %v", err))
		return
	}

	panel := &domain.ReactionPanel{
		GuildID:       i.GuildID,
		ChannelID:     targetChannelID,
		Title:         title,
		Intro:         intro,
		ColorHex:      colorVal,
		BannerFile:    bannerFile,
		ThumbnailFile: thumbFile,
	}

	embed := buildPanelEmbed(panel, nil)
	files := buildDiscordFiles(bannerAsset, thumbAsset)

	// 2. Send the Embed + Multipart EC2 Image Files to Discord
	msg, err := s.ChannelMessageSendComplex(targetChannelID, &discordgo.MessageSend{
		Embeds: []*discordgo.MessageEmbed{embed},
		Files:  files,
	})
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to post panel to <#%s>: %v", targetChannelID, err))
		return
	}

	// 3. Persist the panel metadata to PostgreSQL
	panel.MessageID = msg.ID
	if err := h.svc.SavePanelMetadata(ctx, i.Member.User.ID, i.Member.Roles, panel); err != nil {
		_ = s.ChannelMessageDelete(targetChannelID, msg.ID)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to save panel metadata: %v", err))
		return
	}

	common.RespondEphemeral(s, i, fmt.Sprintf(
		"✅ **Reaction Role Panel Created in <#%s> with EC2 Photos!**\n• **Message ID:** `%s`\n• Next step: Run `/reaction-panel add-role message_id:%s` to link emojis and roles.",
		targetChannelID, msg.ID, msg.ID,
	))
}

// handleSetImage replaces or removes the EC2 image files attached to an existing panel message.
func (h *ReactionRoleHandler) handleSetImage(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	optMap := optionsToMap(opts)
	messageID := strings.TrimSpace(optMap["message_id"].StringValue())

	var bannerFile, thumbFile string
	if bOpt, ok := optMap["banner_file"]; ok {
		bannerFile = strings.TrimSpace(bOpt.StringValue())
	}
	if tOpt, ok := optMap["thumbnail_file"]; ok {
		thumbFile = strings.TrimSpace(tOpt.StringValue())
	}

	clearImages := false
	if cOpt, ok := optMap["clear_images"]; ok {
		clearImages = cOpt.BoolValue()
	}

	if !clearImages && bannerFile == "" && thumbFile == "" {
		common.RespondEphemeral(s, i, "⚠️ Specify a `banner_file`, `thumbnail_file`, or set `clear_images: True`.")
		return
	}

	var explicitChannelID string
	if cOpt, ok := optMap["channel"]; ok && cOpt.ChannelValue(s) != nil {
		explicitChannelID = cOpt.ChannelValue(s).ID
	}

	channelID, _, err := h.resolveMessageChannel(ctx, s, i.GuildID, i.ChannelID, messageID, explicitChannelID)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not find message `%s` in any accessible channel.", messageID))
		return
	}

	panel, bannerAsset, thumbAsset, err := h.svc.UpdatePanelImages(
		ctx, i.Member.User.ID, i.Member.Roles,
		i.GuildID, messageID, bannerFile, thumbFile, clearImages,
	)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to update panel images: %v", err))
		return
	}

	bindings, err := h.svc.ListMessageBindings(ctx, i.GuildID, messageID)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to load panel bindings: %v", err))
		return
	}

	embed := buildPanelEmbed(panel, bindings)
	files := buildDiscordFiles(bannerAsset, thumbAsset)
	emptyAttachments := []*discordgo.MessageAttachment{} // Clears previous message attachments before uploading new ones

	_, err = s.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID:          messageID,
		Channel:     channelID,
		Embeds:      &[]*discordgo.MessageEmbed{embed},
		Files:       files,
		Attachments: &emptyAttachments,
	})
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("⚠️ Database updated, but Discord message edit failed in <#%s>: %v", channelID, err))
		return
	}

	common.RespondEphemeral(s, i, fmt.Sprintf("✅ Updated EC2 photos on panel `%s` in <#%s>!", messageID, channelID))
}

// buildPanelEmbed binds local EC2 filenames via Discord's "attachment://<filename>" URI scheme.
func buildPanelEmbed(panel *domain.ReactionPanel, bindings []*domain.ReactionRole) *discordgo.MessageEmbed {
	var lines []string
	for _, b := range bindings {
		badge := ""
		if b.RequiresVerified {
			badge = " *(18+ Verified)*"
		}
		if b.Description != "" {
			lines = append(lines, fmt.Sprintf("%s — <@&%s> • %s%s", b.EmojiDisplay, b.RoleID, b.Description, badge))
		} else {
			lines = append(lines, fmt.Sprintf("%s — <@&%s>%s", b.EmojiDisplay, b.RoleID, badge))
		}
	}

	fieldVal := "*No roles linked yet. Staff can add roles using `/reaction-panel add-role`.*"
	if len(lines) > 0 {
		fieldVal = strings.Join(lines, "\n")
	}

	embed := &discordgo.MessageEmbed{
		Title:       panel.Title,
		Description: panel.Intro,
		Color:       panel.ColorHex,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:  "Available Roles",
				Value: fieldVal,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "React below to toggle roles • Unreact to remove",
		},
	}

	// Reference the uploaded multipart files using attachment://
	if panel.BannerFile != "" {
		embed.Image = &discordgo.MessageEmbedImage{
			URL: "attachment://" + panel.BannerFile,
		}
	}
	if panel.ThumbnailFile != "" {
		embed.Thumbnail = &discordgo.MessageEmbedThumbnail{
			URL: "attachment://" + panel.ThumbnailFile,
		}
	}

	return embed
}

// buildDiscordFiles converts validated EC2 AssetFiles into discordgo.File structs for upload.
func buildDiscordFiles(banner, thumb *storage.AssetFile) []*discordgo.File {
	var files []*discordgo.File
	if banner != nil {
		files = append(files, &discordgo.File{
			Name:        banner.Name,
			ContentType: banner.ContentType,
			Reader:      banner.Reader,
		})
	}
	// Avoid uploading duplicate file if the same image is used for both banner and thumbnail
	if thumb != nil && (banner == nil || thumb.Name != banner.Name) {
		files = append(files, &discordgo.File{
			Name:        thumb.Name,
			ContentType: thumb.ContentType,
			Reader:      thumb.Reader,
		})
	}
	return files
}

func parseHexColor(raw string) (int, error) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	val, err := strconv.ParseInt(cleaned, 16, 32)
	return int(val), err
}

