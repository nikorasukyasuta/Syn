package honeypot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
	"syn/internal/service"
)

// HandleMessageCreate intercepts messages posted in the Honeypot channel and quarantines the author.
func (h *HoneypotHandler) HandleMessageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m == nil || m.Author == nil || m.Author.Bot {
		return
	}
	if h.svc == nil || !h.svc.IsHoneypotChannel(m.ChannelID) {
		return
	}

	guildID := m.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}
	if h.cfg != nil && h.cfg.GuildID != "" && guildID != "" && guildID != h.cfg.GuildID {
		return
	}

	// Capture content snippet before deleting the message
	msgPreview := strings.TrimSpace(m.Content)
	if len(m.Attachments) > 0 {
		if msgPreview != "" {
			msgPreview += fmt.Sprintf(" [+%d attachment(s)]", len(m.Attachments))
		} else {
			msgPreview = fmt.Sprintf("[%d attachment(s)]", len(m.Attachments))
		}
	}
	if len([]rune(msgPreview)) > 300 {
		msgPreview = string([]rune(msgPreview)[:300]) + "..."
	}
	if msgPreview == "" {
		msgPreview = "*[Empty / sticker / embed message]*"
	}

	// Always delete the message in the honeypot channel immediately
	if err := s.ChannelMessageDelete(m.ChannelID, m.ID); err != nil {
		h.logger.Warn("failed to delete message in honeypot channel",
			"channel_id", m.ChannelID,
			"message_id", m.ID,
			"author_id", m.Author.ID,
			"error", err,
		)
	}

	// Exempt Server Staff from being quarantined if they accidentally type in the honeypot channel
	if h.isStaffMember(m.Member) {
		h.logger.Info("ignored staff message in honeypot channel (deleted message without quarantining)",
			"channel_id", m.ChannelID,
			"user_id", m.Author.ID,
			"username", m.Author.Username,
		)
		return
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(m.Author.ID)
		defer unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	q, created, err := h.svc.Quarantine(ctx, guildID, m.Author.ID, m.Author.Username, m.ChannelID, m.ID)
	if err != nil {
		h.logger.Error("failed to quarantine honeypot poster",
			"guild_id", guildID,
			"user_id", m.Author.ID,
			"username", m.Author.Username,
			"error", err,
		)
		return
	}
	if !created || q == nil {
		return
	}

	h.sendQuarantineDM(s, m.Author.ID, m.ChannelID, q)
	h.sendStaffQuarantineAlert(s, q, msgPreview)

	// Clean up any other spam messages posted by this user across the server within the last 5 minutes,
	// while leaving all other users' messages intact.
	go h.PurgeRecentUserMessages(s, guildID, m.Author.ID, 5*time.Minute)
}

// PurgeRecentUserMessages scans writable text channels in the guild and deletes messages
// authored by targetUserID sent within window (5 minutes), leaving all other messages untouched.
func (h *HoneypotHandler) PurgeRecentUserMessages(s *discordgo.Session, guildID, targetUserID string, window time.Duration) {
	if s == nil || guildID == "" || targetUserID == "" || window <= 0 {
		return
	}

	channels, err := s.GuildChannels(guildID)
	if err != nil {
		h.logger.Warn("failed to fetch guild channels for honeypot message purge", "guild_id", guildID, "error", err)
		return
	}

	cutoff := time.Now().UTC().Add(-window)
	deletedTotal := 0

	for _, ch := range channels {
		if ch == nil {
			continue
		}
		// Only check text-based channels
		if ch.Type != discordgo.ChannelTypeGuildText &&
			ch.Type != discordgo.ChannelTypeGuildNews &&
			ch.Type != discordgo.ChannelTypeGuildPublicThread &&
			ch.Type != discordgo.ChannelTypeGuildPrivateThread {
			continue
		}

		msgs, err := s.ChannelMessages(ch.ID, 100, "", "", "")
		if err != nil {
			continue
		}

		var toDelete []string
		for _, msg := range msgs {
			if msg == nil || msg.Author == nil || msg.Author.ID != targetUserID {
				continue
			}

			// If timestamp is before cutoff (older than 5 minutes), skip
			if !msg.Timestamp.IsZero() && msg.Timestamp.Before(cutoff) {
				continue
			}

			toDelete = append(toDelete, msg.ID)
		}

		if len(toDelete) == 0 {
			continue
		}

		if len(toDelete) == 1 {
			if err := s.ChannelMessageDelete(ch.ID, toDelete[0]); err == nil {
				deletedTotal++
			}
		} else {
			if err := s.ChannelMessagesBulkDelete(ch.ID, toDelete); err == nil {
				deletedTotal += len(toDelete)
			} else {
				// Fallback to individual deletion if bulk delete fails
				for _, msgID := range toDelete {
					if dErr := s.ChannelMessageDelete(ch.ID, msgID); dErr == nil {
						deletedTotal++
					}
				}
			}
		}
	}

	if deletedTotal > 0 {
		h.logger.Info("purged recent spam messages from quarantined user",
			"guild_id", guildID,
			"user_id", targetUserID,
			"deleted_count", deletedTotal,
			"window", window.String(),
		)
	}
}

func (h *HoneypotHandler) sendQuarantineDM(s *discordgo.Session, userID, channelID string, q *domain.SpamQuarantine) {
	dmCh, err := s.UserChannelCreate(userID)
	if err != nil || dmCh == nil {
		return
	}

	embed := &discordgo.MessageEmbed{
		Title: "⛔ You Have Been Placed in Spammer Quarantine",
		Description: fmt.Sprintf(
			"You sent a message in <#%s>, which is clearly marked as our **Automated Bot Spam-Trap (Honeypot)** channel.\n\n"+
				"Your account has been assigned the **Spammer** quarantine role and your previous roles have been temporarily removed.",
			channelID,
		),
		Color: 0xED4245,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "⏳ Automatic Kick Deadline (3 Days)",
				Value:  fmt.Sprintf("If Server Staff do not remove your quarantine by **<t:%d:F>** (<t:%d:R>), you will be **automatically kicked** from the server.", q.KickAt.Unix(), q.KickAt.Unix()),
				Inline: false,
			},
			{
				Name:   "🙋 Are You a Human Who Made a Mistake?",
				Value:  "Please open an **Account Issue / Support Ticket** in the server or contact a **Server Staff** member so they can verify you and remove your quarantine.",
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Anti-Spam Quarantine System",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_, _ = s.ChannelMessageSendEmbed(dmCh.ID, embed)
}

func (h *HoneypotHandler) sendStaffQuarantineAlert(s *discordgo.Session, q *domain.SpamQuarantine, msgPreview string) {
	if h.cfg == nil {
		return
	}
	alertChID := strings.TrimSpace(h.cfg.StaffAlertChannelID)
	if alertChID == "" {
		alertChID = strings.TrimSpace(h.cfg.TicketLogChannelID)
	}
	if alertChID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🍯 Honeypot Triggered — Member Quarantined",
		Description: fmt.Sprintf("<@%s> (`%s`) posted in the Honeypot channel <#%s> and was automatically placed in **Spammer** quarantine.", q.UserID, q.Username, q.ChannelID),
		Color:       0xED4245,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "User",
				Value:  fmt.Sprintf("<@%s> (`%s`)", q.UserID, q.UserID),
				Inline: true,
			},
			{
				Name:   "Roles Stripped",
				Value:  fmt.Sprintf("`%d` role(s) saved for restoration", len(q.RemovedRoleIDs)),
				Inline: true,
			},
			{
				Name:   "3-Day Auto-Kick Deadline",
				Value:  fmt.Sprintf("<t:%d:F> (<t:%d:R>)", q.KickAt.Unix(), q.KickAt.Unix()),
				Inline: false,
			},
			{
				Name:   "Intercepted Message Content (Deleted)",
				Value:  msgPreview,
				Inline: false,
			},
			{
				Name:   "Staff Action",
				Value:  fmt.Sprintf("Click the button below or run `/unquarantine user:<@%s>` to release if this was a human false-positive.", q.UserID),
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Honeypot Quarantine • 3-Day Auto-Kick Active",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	components := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: HoneypotReleaseButtonPrefix + q.UserID,
					Label:    "Release from Quarantine",
					Style:    discordgo.SuccessButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🔓"},
				},
			},
		},
	}

	_, _ = s.ChannelMessageSendComplex(alertChID, &discordgo.MessageSend{
		Embeds:     []*discordgo.MessageEmbed{embed},
		Components: components,
	})
}

func (h *HoneypotHandler) sendStaffReleaseNotice(s *discordgo.Session, q *domain.SpamQuarantine, targetUserID, actorID string) {
	if h.cfg == nil || s == nil {
		return
	}
	alertChID := strings.TrimSpace(h.cfg.StaffAlertChannelID)
	if alertChID == "" {
		alertChID = strings.TrimSpace(h.cfg.TicketLogChannelID)
	}
	if alertChID == "" {
		return
	}

	restored := 0
	if q != nil {
		restored = len(q.RemovedRoleIDs)
	}

	embed := &discordgo.MessageEmbed{
		Title:       "🔓 Spammer Quarantine Released",
		Description: fmt.Sprintf("<@%s> was removed from Honeypot Spammer quarantine by <@%s>. Restored `%d` role(s) and cancelled the 3-day auto-kick timer.", targetUserID, actorID, restored),
		Color:       0x57F287,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
	}
	_, _ = s.ChannelMessageSendEmbed(alertChID, embed)
}

func (h *HoneypotHandler) handleQuarantineOutcome(q *domain.SpamQuarantine, outcome string) {
	if h.session == nil || h.cfg == nil || q == nil {
		return
	}
	alertChID := strings.TrimSpace(h.cfg.StaffAlertChannelID)
	if alertChID == "" {
		alertChID = strings.TrimSpace(h.cfg.TicketLogChannelID)
	}
	if alertChID == "" {
		return
	}

	switch outcome {
	case service.OutcomeKicked:
		embed := &discordgo.MessageEmbed{
			Title:       "🥾 Quarantined Spammer Auto-Kicked (3 Days Elapsed)",
			Description: fmt.Sprintf("<@%s> (`%s`) was **automatically kicked** from the server because their Honeypot **Spammer** quarantine was not removed within 3 days.", q.UserID, q.Username),
			Color:       0xED4245,
			Fields: []*discordgo.MessageEmbedField{
				{
					Name:   "Quarantined At",
					Value:  fmt.Sprintf("<t:%d:F>", q.QuarantinedAt.Unix()),
					Inline: true,
				},
				{
					Name:   "Kicked At",
					Value:  fmt.Sprintf("<t:%d:F>", time.Now().UTC().Unix()),
					Inline: true,
				},
			},
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
		_, _ = h.session.ChannelMessageSendEmbed(alertChID, embed)

	case service.OutcomeManualRoleDrop:
		embed := &discordgo.MessageEmbed{
			Title:       "🔓 Spammer Role Manually Removed",
			Description: fmt.Sprintf("The **Spammer** role was manually removed from <@%s> (`%s`), so their quarantine was marked released and their previous roles were restored.", q.UserID, q.Username),
			Color:       0x57F287,
			Timestamp:   time.Now().UTC().Format(time.RFC3339),
		}
		_, _ = h.session.ChannelMessageSendEmbed(alertChID, embed)
	}
}

