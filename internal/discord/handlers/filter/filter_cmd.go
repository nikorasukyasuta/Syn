package filter

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
)

// FilterCommandDefinition returns the Discord slash command schema for /filter.
// DefaultMemberPermissions is left nil so non-Administrator Server Staff can invoke it;
// access is enforced by the Bot's RBAC middleware and handler checks.
func FilterCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "filter",
		Description:  "Manage word filters and reload cache (Staff Only)",
		DMPermission: &dmPermission,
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
// DefaultMemberPermissions is left nil so Staff Moderators without Administrator can see and run it.
func WarningsCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "warnings",
		Description:  "View moderation warning history for a user (Staff & Moderators)",
		DMPermission: &dmPermission,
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

// WarnCommandDefinition returns the Discord slash command schema for /warn (Staff & Moderators).
// DefaultMemberPermissions is left nil so Staff Moderators without Administrator can see and run it;
// access is enforced by the Bot's moderator/staff middleware and handler checks.
func WarnCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "warn",
		Description:  "[Staff/Mod] Issue an official moderation warning to a server member",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "user",
				Description: "The member receiving the official moderation warning",
				Type:        discordgo.ApplicationCommandOptionUser,
				Required:    true,
			},
			{
				Name:        "reason",
				Description: "Reason for issuing the warning (recorded in audit & moderation history)",
				Type:        discordgo.ApplicationCommandOptionString,
				Required:    true,
			},
			{
				Name:        "rule",
				Description: "Optional server rule or guideline violated (defaults to 'Staff Moderation')",
				Type:        discordgo.ApplicationCommandOptionString,
				Required:    false,
			},
			{
				Name:        "message",
				Description: "Optional offending message snippet or incident context",
				Type:        discordgo.ApplicationCommandOptionString,
				Required:    false,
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

// HandleWarningsCommand processes /warnings user:<@user> (Staff & Moderators).
func (h *FilterHandler) HandleWarningsCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if !h.canModerate(i.Member) {
		h.respondEphemeral(s, i, "❌ Access Denied: `/warnings` is restricted to server staff and moderators.")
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
		msgSnippet := strings.TrimSpace(w.MessageContent)
		if msgSnippet == "" {
			msgSnippet = strings.TrimSpace(w.Reason)
		}
		if len(msgSnippet) > 100 {
			msgSnippet = msgSnippet[:100] + "..."
		}
		val := fmt.Sprintf("Admin: <@%s>\nRule: `||%s||`", w.AdminID, w.RuleMatched)
		if strings.TrimSpace(w.Reason) != "" && w.Reason != w.MessageContent {
			val += fmt.Sprintf("\nReason: %s", w.Reason)
		}
		if msgSnippet != "" {
			val += fmt.Sprintf("\nMessage: > %s", msgSnippet)
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   fmt.Sprintf("Warning #%d • <t:%d:d>", len(warnings)-idx, w.CreatedAt.Unix()),
			Value:  val,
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

// HandleWarnCommand processes /warn user:<@user> reason:<...> [rule:<...>] [message:<...>] (Staff & Moderators).
func (h *FilterHandler) HandleWarnCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || i.Member.User == nil || !h.canModerate(i.Member) {
		h.respondEphemeral(s, i, "❌ Access Denied: `/warn` is restricted to server staff and moderators.")
		return
	}

	cmdData := i.ApplicationCommandData()
	optMap := common.OptionsToMap(cmdData.Options)

	targetUser := common.ResolveTargetUser(s, cmdData, optMap["user"])
	if targetUser == nil || targetUser.Bot {
		h.respondEphemeral(s, i, "❌ Please select a valid human server member to warn.")
		return
	}

	reason := ""
	if opt, ok := optMap["reason"]; ok {
		reason = strings.TrimSpace(opt.StringValue())
	}
	if reason == "" {
		h.respondEphemeral(s, i, "❌ A warning `reason` is required.")
		return
	}

	rule := "Staff Moderation"
	if opt, ok := optMap["rule"]; ok && strings.TrimSpace(opt.StringValue()) != "" {
		rule = strings.TrimSpace(opt.StringValue())
	}

	msgContext := reason
	if opt, ok := optMap["message"]; ok && strings.TrimSpace(opt.StringValue()) != "" {
		msgContext = strings.TrimSpace(opt.StringValue())
	}

	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}
	adminID := i.Member.User.ID

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	ticketID := ""
	if h.ticketSvc != nil && i.ChannelID != "" {
		if t, tErr := h.ticketSvc.GetTicketByChannel(ctx, guildID, i.ChannelID); tErr == nil && t != nil {
			ticketID = t.ID
		}
	}

	warning := &domain.UserWarning{
		GuildID:        guildID,
		UserID:         targetUser.ID,
		AdminID:        adminID,
		MessageContent: msgContext,
		RuleMatched:    rule,
		ChannelID:      i.ChannelID,
		TicketID:       ticketID,
		Reason:         reason,
		CreatedAt:      time.Now().UTC(),
	}

	if err := h.filterSvc.RecordWarning(ctx, warning); err != nil {
		h.logger.Error("failed to record manual staff warning", "error", err, "user_id", targetUser.ID, "admin_id", adminID)
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Failed to record warning in database: %v", err))
		return
	}

	totalWarnings := 1
	if allWarnings, wErr := h.filterSvc.GetWarnings(ctx, guildID, targetUser.ID); wErr == nil && len(allWarnings) > 0 {
		totalWarnings = len(allWarnings)
	}

	// Attempt to notify the warned member via DM
	dmSent := false
	if dm, dmErr := s.UserChannelCreate(targetUser.ID); dmErr == nil && dm != nil {
		dmEmbed := &discordgo.MessageEmbed{
			Title: "⚠️ Official Moderation Warning — Kink Utopia",
			Description: fmt.Sprintf(
				"You have received an official moderation warning from Server Staff.\n\n"+
					"• **Reason:** %s\n"+
					"• **Rule / Guideline:** `%s`\n"+
					"• **Total Warnings on File:** `%d`\n\n"+
					"*Please review the server rules and respect community boundaries. If you have questions regarding this warning, please open a Support Ticket.*",
				reason, rule, totalWarnings,
			),
			Color:     0xE74C3C,
			Timestamp: warning.CreatedAt.Format(time.RFC3339),
		}
		if _, sErr := s.ChannelMessageSendEmbed(dm.ID, dmEmbed); sErr == nil {
			dmSent = true
		}
	}

	// Post moderation warning log to ticket/staff log channel
	h.logStaffWarning(s, warning, totalWarnings, dmSent)

	// Publish to Shame Board (if configured)
	if h.onWarningRecorded != nil {
		h.onWarningRecorded(ctx, s, warning, totalWarnings)
	}

	dmStatus := "📨 Delivered via DM"
	if !dmSent {
		dmStatus = "⚠️ Could not DM user (DMs closed)"
	}

	confirmEmbed := &discordgo.MessageEmbed{
		Title: "⚠️ Official Moderation Warning Issued",
		Description: fmt.Sprintf(
			"Recorded formal warning **#%d** for <@%s> (`%s`).",
			totalWarnings, targetUser.ID, targetUser.ID,
		),
		Color: 0xE74C3C,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Warned Member",
				Value:  fmt.Sprintf("<@%s>", targetUser.ID),
				Inline: true,
			},
			{
				Name:   "Issued By",
				Value:  fmt.Sprintf("<@%s>", adminID),
				Inline: true,
			},
			{
				Name:   "Total Warnings",
				Value:  fmt.Sprintf("`%d`", totalWarnings),
				Inline: true,
			},
			{
				Name:   "Rule / Policy",
				Value:  fmt.Sprintf("`%s`", rule),
				Inline: true,
			},
			{
				Name:   "User Notification",
				Value:  dmStatus,
				Inline: true,
			},
			{
				Name:   "Reason",
				Value:  reason,
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Moderation & Safety Suite",
		},
		Timestamp: warning.CreatedAt.Format(time.RFC3339),
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{confirmEmbed},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

func (h *FilterHandler) logStaffWarning(s *discordgo.Session, w *domain.UserWarning, totalWarnings int, dmSent bool) {
	if s == nil || w == nil || h.cfg == nil {
		return
	}
	logChID := h.cfg.TicketLogChannelID
	if logChID == "" {
		logChID = h.cfg.StaffAlertChannelID
	}
	if logChID == "" && h.cache != nil {
		if id, ok := h.cache.GetChannelID("ticket-logs"); ok {
			logChID = id
		} else if id, ok := h.cache.GetChannelID("ticket-log"); ok {
			logChID = id
		}
	}
	if logChID == "" {
		return
	}

	dmStatus := "Delivered"
	if !dmSent {
		dmStatus = "Failed (DMs closed)"
	}

	embed := &discordgo.MessageEmbed{
		Title:       "⚠️ Staff Warning Issued",
		Description: fmt.Sprintf("<@%s> issued warning **#%d** to <@%s>.", w.AdminID, totalWarnings, w.UserID),
		Color:       0xE67E22,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Member",
				Value:  fmt.Sprintf("<@%s> (`%s`)", w.UserID, w.UserID),
				Inline: true,
			},
			{
				Name:   "Staff Member",
				Value:  fmt.Sprintf("<@%s> (`%s`)", w.AdminID, w.AdminID),
				Inline: true,
			},
			{
				Name:   "Rule / Policy",
				Value:  fmt.Sprintf("`%s`", w.RuleMatched),
				Inline: true,
			},
			{
				Name:   "Reason",
				Value:  w.Reason,
				Inline: false,
			},
			{
				Name:   "Context Channel",
				Value:  fmt.Sprintf("<#%s>", w.ChannelID),
				Inline: true,
			},
			{
				Name:   "DM Notification",
				Value:  dmStatus,
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • Total Warnings for Member: %d", totalWarnings),
		},
		Timestamp: w.CreatedAt.Format(time.RFC3339),
	}

	_, _ = s.ChannelMessageSendEmbed(logChID, embed)
}

