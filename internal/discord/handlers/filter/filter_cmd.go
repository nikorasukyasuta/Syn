package filter

import (
	"context"
	"fmt"
	"time"

	"github.com/bwmarrin/discordgo"
)

// FilterCommandDefinition returns the Discord slash command schema for /filter.
func FilterCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:                     "filter",
		Description:              "Manage word filters and reload cache (Staff Only)",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "reload",
				Description: "Reload word filter list from JSON configuration files into cache",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "channel",
						Description: "Specific channel whose filter file to reload (leave blank for global filter)",
						Type:        discordgo.ApplicationCommandOptionChannel,
						Required:    false,
					},
				},
			},
		},
	}
}

// WarningsCommandDefinition returns the Discord slash command schema for /warnings.
func WarningsCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:                     "warnings",
		Description:              "View moderation warning history for a user (Staff Only)",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "user",
				Description: "The member to view warning history for",
				Type:        discordgo.ApplicationCommandOptionUser,
				Required:    true,
			},
		},
	}
}

// HandleFilterCommand processes the /filter reload slash command.
func (h *FilterHandler) HandleFilterCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || !h.filterSvc.IsStaff(i.Member.Roles) {
		h.respondEphemeral(s, i, "❌ Insufficient permissions: `/filter` is restricted to server staff.")
		return
	}

	opts := i.ApplicationCommandData().Options
	if len(opts) == 0 || opts[0].Name != "reload" {
		h.respondEphemeral(s, i, "Please specify `/filter reload [channel]`.")
		return
	}

	subOpts := opts[0].Options
	var targetChannelID string
	for _, opt := range subOpts {
		if opt.Name == "channel" && opt.ChannelValue(s) != nil {
			targetChannelID = opt.ChannelValue(s).ID
		}
	}

	filtersDir := h.cfg.FiltersDir
	if filtersDir == "" {
		filtersDir = "./config/filters"
	}

	if targetChannelID != "" {
		// Specific channel reload: only update cache if file is found!
		found, count, err := h.filterSvc.ReloadChannel(filtersDir, targetChannelID)
		if err != nil {
			h.respondEphemeral(s, i, fmt.Sprintf("❌ Error parsing filter file for <#%s>: %v", targetChannelID, err))
			return
		}
		if !found {
			h.respondEphemeral(s, i, fmt.Sprintf("⚠️ Filter file for <#%s> was not found in `%s`. Existing in-memory cache was not modified.", targetChannelID, filtersDir))
			return
		}
		h.respondEphemeral(s, i, fmt.Sprintf("✅ Successfully reloaded filter cache for <#%s> (%d word(s) cached).", targetChannelID, count))
		return
	}

	// Global filter reload: only update cache if file is found!
	found, count, err := h.filterSvc.ReloadGlobal(filtersDir)
	if err != nil {
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Error parsing global filter file: %v", err))
		return
	}
	if !found {
		h.respondEphemeral(s, i, fmt.Sprintf("⚠️ Global filter file `global.json` was not found in `%s`. Existing in-memory cache was not modified.", filtersDir))
		return
	}
	h.respondEphemeral(s, i, fmt.Sprintf("✅ Successfully reloaded global server filter cache (%d word(s) cached from `global.json`).", count))
}

// HandleWarningsCommand processes /warnings user:<@user> (Staff only).
func (h *FilterHandler) HandleWarningsCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || !h.filterSvc.IsStaff(i.Member.Roles) {
		h.respondEphemeral(s, i, "❌ Access Denied: `/warnings` is restricted to server staff.")
		return
	}

	opts := i.ApplicationCommandData().Options
	if len(opts) == 0 {
		h.respondEphemeral(s, i, "Target user is required.")
		return
	}

	targetUser := opts[0].UserValue(s)
	if targetUser == nil {
		h.respondEphemeral(s, i, "Could not resolve target member.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	warnings, err := h.filterSvc.GetWarnings(ctx, i.GuildID, targetUser.ID)
	if err != nil {
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Error querying warning records: %v", err))
		return
	}

	if len(warnings) == 0 {
		h.respondEphemeral(s, i, fmt.Sprintf("🟢 <@%s> has **0** recorded moderation warnings.", targetUser.ID))
		return
	}

	var fields []*discordgo.MessageEmbedField
	for idx, w := range warnings {
		if idx >= 10 {
			fields = append(fields, &discordgo.MessageEmbedField{
				Name:   "Additional Records",
				Value:  fmt.Sprintf("*... and %d more warning(s)*", len(warnings)-10),
				Inline: false,
			})
			break
		}
		msgSnippet := w.MessageContent
		if len(msgSnippet) > 100 {
			msgSnippet = msgSnippet[:100] + "..."
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name: fmt.Sprintf("Warning #%d • <t:%d:d>", len(warnings)-idx, w.CreatedAt.Unix()),
			Value: fmt.Sprintf("Admin: <@%s>\nRule: `||%s||`\nMessage: > %s",
				w.AdminID, w.RuleMatched, msgSnippet),
			Inline: false,
		})
	}

	embed := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("⚠️ Moderation History • %s", targetUser.Username),
		Description: fmt.Sprintf("Found **%d** formal warning(s) on file for <@%s>.", len(warnings), targetUser.ID),
		Color:       0xF39C12, // Orange
		Fields:      fields,
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("User ID: %s", targetUser.ID),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{embed},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

