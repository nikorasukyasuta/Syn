package honeypot

import (
	"context"
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
)

// EnsureHoneypot provisions or synchronizes:
// 1. The Spammer quarantine role ("Spammer").
// 2. The Honeypot channel ("#⛔-do-not-type-here" or explicitChannelID) with blatant topic & overwrites.
// 3. Channel-level deny overwrites for the Spammer role across standard server channels.
// 4. The pinned blatant warning message and embed inside the Honeypot channel.
func (h *HoneypotHandler) EnsureHoneypot(
	ctx context.Context,
	s *discordgo.Session,
	guildID string,
	explicitChannelID string,
) (string, string, string, error) {
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}
	h.AttachSession(s)

	roleID, err := h.resolveOrCreateSpammerRole(s, guildID)
	if err != nil {
		return "", "", "", err
	}

	channelID, err := h.resolveOrCreateHoneypotChannel(s, guildID, roleID, explicitChannelID)
	if err != nil {
		return "", roleID, "", err
	}

	// Restrict the Spammer role from posting or speaking in other server channels
	h.syncSpammerRoleChannelRestrictions(s, guildID, roleID, channelID)

	// Post or update the blatant warning message in the honeypot channel and pin it
	warnMsgID, err := h.ensureWarningMessage(s, channelID, h.svc.Config().WarningMessageID)
	if err != nil {
		h.logger.Warn("failed to post or update honeypot warning message", "channel_id", channelID, "error", err)
	}

	if err := h.svc.SetConfig(ctx, guildID, channelID, roleID, warnMsgID); err != nil {
		h.logger.Warn("failed to persist honeypot config to database", "error", err)
	}

	return channelID, roleID, warnMsgID, nil
}

func (h *HoneypotHandler) resolveOrCreateSpammerRole(s *discordgo.Session, guildID string) (string, error) {
	hpCfg := h.svc.Config()
	candidateID := strings.TrimSpace(hpCfg.SpammerRoleID)
	if candidateID == "" && h.cfg != nil {
		candidateID = strings.TrimSpace(h.cfg.SpammerRoleID)
	}

	roles, err := s.GuildRoles(guildID)
	if err == nil {
		if candidateID != "" {
			for _, r := range roles {
				if r != nil && r.ID == candidateID {
					return r.ID, nil
				}
			}
		}
		for _, r := range roles {
			if r != nil && strings.EqualFold(strings.TrimSpace(r.Name), domain.DefaultSpammerRoleName) {
				return r.ID, nil
			}
		}
	}

	color := 0xED4245 // Red
	hoist := false
	mentionable := false
	var perms int64 = 0

	created, createErr := s.GuildRoleCreate(guildID, &discordgo.RoleParams{
		Name:        domain.DefaultSpammerRoleName,
		Color:       &color,
		Hoist:       &hoist,
		Permissions: &perms,
		Mentionable: &mentionable,
	})
	if createErr != nil {
		return "", fmt.Errorf("creating %s role: %w", domain.DefaultSpammerRoleName, createErr)
	}

	if h.cache != nil {
		h.cache.SetRole(created.Name, created.ID)
	}
	h.logger.Info("created Spammer quarantine role", "guild_id", guildID, "role_id", created.ID)
	return created.ID, nil
}

func (h *HoneypotHandler) resolveOrCreateHoneypotChannel(
	s *discordgo.Session,
	guildID string,
	spammerRoleID string,
	explicitChannelID string,
) (string, error) {
	botID := ""
	if s.State != nil && s.State.User != nil {
		botID = s.State.User.ID
	}
	overwrites := h.buildHoneypotOverwrites(guildID, botID, spammerRoleID)

	targetID := strings.TrimSpace(explicitChannelID)
	if targetID == "" {
		targetID = strings.TrimSpace(h.svc.Config().ChannelID)
	}
	if targetID == "" && h.cfg != nil {
		targetID = strings.TrimSpace(h.cfg.HoneypotChannelID)
	}

	if targetID != "" {
		if ch, err := s.Channel(targetID); err == nil && ch != nil {
			_, _ = s.ChannelEditComplex(ch.ID, &discordgo.ChannelEdit{
				Topic:                HoneypotChannelTopic,
				PermissionOverwrites: overwrites,
			})
			return ch.ID, nil
		}
	}

	if channels, err := s.GuildChannels(guildID); err == nil {
		for _, ch := range channels {
			if ch == nil || ch.Type != discordgo.ChannelTypeGuildText {
				continue
			}
			lower := strings.ToLower(strings.TrimSpace(ch.Name))
			if lower == domain.DefaultHoneypotChannelName ||
				strings.Contains(lower, "do-not-type-here") ||
				lower == "honeypot" ||
				lower == "⛔-honeypot" {
				_, _ = s.ChannelEditComplex(ch.ID, &discordgo.ChannelEdit{
					Topic:                HoneypotChannelTopic,
					PermissionOverwrites: overwrites,
				})
				return ch.ID, nil
			}
		}
	}

	created, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:                 domain.DefaultHoneypotChannelName,
		Type:                 discordgo.ChannelTypeGuildText,
		Topic:                HoneypotChannelTopic,
		PermissionOverwrites: overwrites,
	})
	if err != nil {
		return "", fmt.Errorf("creating honeypot channel: %w", err)
	}

	if h.cache != nil {
		h.cache.SetChannel(created.Name, created.ID)
	}
	h.logger.Info("created honeypot spam-trap channel", "guild_id", guildID, "channel_id", created.ID)
	return created.ID, nil
}

// buildHoneypotOverwrites configures the Honeypot channel permissions:
//   - @everyone, Unverified, and Verified roles can view and send plain text messages (so spam bots fall into the trap),
//     while attachments, embeds, threads, and reactions are denied to keep spam clean.
//   - Spammer role is explicitly denied ViewChannel and SendMessages so caught spammers cannot keep posting.
//   - Bot has full ManageMessages/SendMessages/EmbedLinks permissions.
func (h *HoneypotHandler) buildHoneypotOverwrites(guildID, botID, spammerRoleID string) []*discordgo.PermissionOverwrite {
	trapAllow := int64(discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory | discordgo.PermissionSendMessages)
	trapDeny := int64(
		discordgo.PermissionAttachFiles |
			discordgo.PermissionEmbedLinks |
			discordgo.PermissionAddReactions |
			discordgo.PermissionCreatePublicThreads |
			discordgo.PermissionCreatePrivateThreads |
			discordgo.PermissionSendMessagesInThreads |
			discordgo.PermissionMentionEveryone,
	)

	overwrites := []*discordgo.PermissionOverwrite{
		{
			ID:    guildID,
			Type:  discordgo.PermissionOverwriteTypeRole,
			Allow: trapAllow,
			Deny:  trapDeny,
		},
	}

	seen := map[string]bool{guildID: true}
	if h.cfg != nil {
		for _, rID := range []string{h.cfg.UnverifiedRoleID, h.cfg.VerifiedRoleID, h.cfg.IDVerifiedRoleID} {
			rID = strings.TrimSpace(rID)
			if rID != "" && !seen[rID] {
				seen[rID] = true
				overwrites = append(overwrites, &discordgo.PermissionOverwrite{
					ID:    rID,
					Type:  discordgo.PermissionOverwriteTypeRole,
					Allow: trapAllow,
					Deny:  trapDeny,
				})
			}
		}
	}

	if spammerRoleID != "" && !seen[spammerRoleID] {
		seen[spammerRoleID] = true
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:    spammerRoleID,
			Type:  discordgo.PermissionOverwriteTypeRole,
			Allow: 0,
			Deny: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionSendMessagesInThreads |
				discordgo.PermissionAddReactions,
		})
	}

	if botID != "" {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:   botID,
			Type: discordgo.PermissionOverwriteTypeMember,
			Allow: discordgo.PermissionViewChannel |
				discordgo.PermissionSendMessages |
				discordgo.PermissionReadMessageHistory |
				discordgo.PermissionEmbedLinks |
				discordgo.PermissionManageMessages |
				discordgo.PermissionManageChannels,
			Deny: 0,
		})
	}

	return overwrites
}

// syncSpammerRoleChannelRestrictions ensures the Spammer role is denied posting/speaking permissions
// across standard server channels while still allowing access to the Ticket Creation Hub so a false-positive
// human user can click a button to open an appeal ticket.
func (h *HoneypotHandler) syncSpammerRoleChannelRestrictions(s *discordgo.Session, guildID, spammerRoleID, honeypotChannelID string) {
	if s == nil || guildID == "" || spammerRoleID == "" {
		return
	}
	channels, err := s.GuildChannels(guildID)
	if err != nil {
		return
	}

	ticketCategoryID := ""
	if h.cfg != nil {
		ticketCategoryID = strings.TrimSpace(h.cfg.TicketCategoryID)
	}

	spammerDeny := int64(
		discordgo.PermissionSendMessages |
			discordgo.PermissionSendMessagesInThreads |
			discordgo.PermissionCreatePublicThreads |
			discordgo.PermissionCreatePrivateThreads |
			discordgo.PermissionAddReactions |
			discordgo.PermissionAttachFiles |
			discordgo.PermissionEmbedLinks |
			discordgo.PermissionVoiceConnect |
			discordgo.PermissionVoiceSpeak,
	)

	for _, ch := range channels {
		if ch == nil || ch.ID == honeypotChannelID {
			continue
		}
		// Do not restrict active private ticket channels inside the ticket category
		// (except the read-only ticket hub where buttons are used).
		if ticketCategoryID != "" && ch.ParentID == ticketCategoryID && ch.Name != common.DefaultTicketHubChannelName {
			continue
		}
		if ch.Type == discordgo.ChannelTypeGuildCategory || ch.Type == discordgo.ChannelTypeGuildText || ch.Type == discordgo.ChannelTypeGuildVoice {
			var allow int64 = 0
			deny := spammerDeny
			if ch.Name == common.DefaultTicketHubChannelName {
				// Allow quarantined users to view the Ticket Creation Hub so false-positives can open an Account Issue ticket
				allow = discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory
			} else {
				deny |= discordgo.PermissionViewChannel
			}
			_ = s.ChannelPermissionSet(ch.ID, spammerRoleID, discordgo.PermissionOverwriteTypeRole, allow, deny)
		}
	}
}

func (h *HoneypotHandler) ensureWarningMessage(s *discordgo.Session, channelID, existingMsgID string) (string, error) {
	content := BuildHoneypotWarningContent()
	embed := BuildHoneypotWarningEmbed()

	if existingMsgID != "" {
		if msg, err := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID:      existingMsgID,
			Channel: channelID,
			Content: &content,
			Embeds:  &[]*discordgo.MessageEmbed{embed},
		}); err == nil && msg != nil {
			_ = s.ChannelMessagePin(channelID, msg.ID)
			return msg.ID, nil
		}
	}

	// Check recent messages in the channel to see if the bot already posted the warning message
	if msgs, err := s.ChannelMessages(channelID, 20, "", "", ""); err == nil {
		for _, m := range msgs {
			if m != nil && m.Author != nil && m.Author.Bot && len(m.Embeds) > 0 && strings.Contains(m.Embeds[0].Title, "DO NOT TYPE IN THIS CHANNEL") {
				if edited, editErr := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
					ID:      m.ID,
					Channel: channelID,
					Content: &content,
					Embeds:  &[]*discordgo.MessageEmbed{embed},
				}); editErr == nil && edited != nil {
					_ = s.ChannelMessagePin(channelID, edited.ID)
					return edited.ID, nil
				}
			}
		}
	}

	sent, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content: content,
		Embeds:  []*discordgo.MessageEmbed{embed},
	})
	if err != nil {
		return "", err
	}
	_ = s.ChannelMessagePin(channelID, sent.ID)
	return sent.ID, nil
}

// BuildHoneypotWarningContent returns the blatant plain-text header above the Honeypot warning embed.
func BuildHoneypotWarningContent() string {
	return "# ⛔ STOP! DO NOT TYPE IN THIS CHANNEL! ⛔\n" +
		"**HUMANS: DO NOT SEND ANY MESSAGE, IMAGE, OR EMOJI HERE!**\n" +
		"This channel is an **automated bot spam-trap (honeypot)**. Typing anything here will **immediately quarantine your account** with the **Spammer** role and **automatically kick you from the server after 3 days** unless Server Staff remove the quarantine."
}

// BuildHoneypotWarningEmbed constructs the blatant warning embed displayed inside the Honeypot channel.
func BuildHoneypotWarningEmbed() *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title: "🚨 ⛔ AUTOMATED SPAM-BOT HONEYPOT — DO NOT POST HERE! ⛔ 🚨",
		Description: "**Regular members must NEVER type in this channel.**\n\n" +
			"Compromised accounts and automated spam-bots blindly post links and messages into every writable channel they see. This channel exists **solely** to catch and isolate them automatically.",
		Color: 0xED4245, // Bright Crimson Red
		Fields: []*discordgo.MessageEmbedField{
			{
				Name: "🔒 What Happens If You Type Here?",
				Value: "1. Your message is **deleted immediately**.\n" +
					"2. All of your current server roles are **stripped**.\n" +
					"3. You are assigned the **Spammer** quarantine role, locking your access to the server.",
				Inline: false,
			},
			{
				Name: "⏳ 3-Day Automatic Kick Timer (72 Hours)",
				Value: "If the **Spammer** quarantine is **not removed by Server Staff within 3 days (72 hours)**, the bot will **automatically kick you from the server**.",
				Inline: false,
			},
			{
				Name: "🙋 Typed Here by Mistake?",
				Value: "If you are a real human who accidentally sent a message here, please **open an Account Issue / Support Ticket** or message a Server Staff member so they can verify you and run `/unquarantine` to restore your roles.",
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Automated Anti-Spam Honeypot • Do Not Type Here",
		},
	}
}

