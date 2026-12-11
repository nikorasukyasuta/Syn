package ticket

import (
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
)

const (
	ownerThreadPrefix          = "owner-thread-"
	ownerThreadCloseButtonID   = "btn_owner_thread_close"
	ownerThreadCloseModalID    = "modal_owner_thread_close"
	ownerThreadParticipantPerm = int64(
		discordgo.PermissionViewChannel |
			discordgo.PermissionSendMessages |
			discordgo.PermissionReadMessageHistory |
			discordgo.PermissionAttachFiles |
			discordgo.PermissionEmbedLinks,
	)
	ownerThreadOwnerPerm = int64(
		discordgo.PermissionViewChannel |
			discordgo.PermissionSendMessages |
			discordgo.PermissionReadMessageHistory |
			discordgo.PermissionAttachFiles |
			discordgo.PermissionEmbedLinks |
			discordgo.PermissionManageMessages |
			discordgo.PermissionManageChannels,
	)
)

// OwnerThreadCommandDefinition returns the Server Owner-only /owner-thread slash command schema
// for creating and managing temporary private text threads visible exclusively to Server Owners
// and the specified added users to sort out ticket issues.
func OwnerThreadCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = discordgo.PermissionAdministrator
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:                     "owner-thread",
		Description:              "[Owners Only] Create and manage temporary private text threads with specified users for ticket issues",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Name:        "create",
				Description: "[Owners Only] Create a temporary private text thread visible only to Owners and specified users",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "user",
						Description: "First member to add to the private owner thread",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
					{
						Name:        "topic",
						Description: "Ticket issue or topic for this temporary thread",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
					{
						Name:        "user2",
						Description: "Optional 2nd member to include",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
					{
						Name:        "user3",
						Description: "Optional 3rd member to include",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
					{
						Name:        "user4",
						Description: "Optional 4th member to include",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
					{
						Name:        "user5",
						Description: "Optional 5th member to include",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    false,
					},
				},
			},
			{
				Name:        "add",
				Description: "[Owners Only] Add another user to the current private owner thread",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "user",
						Description: "Member to grant access to this private owner thread",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
				},
			},
			{
				Name:        "remove",
				Description: "[Owners Only] Remove a user from the current private owner thread",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "user",
						Description: "Member to remove from this private owner thread",
						Type:        discordgo.ApplicationCommandOptionUser,
						Required:    true,
					},
				},
			},
			{
				Name:        "close",
				Description: "[Owners Only] Close, log, and delete the current temporary private owner thread",
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Options: []*discordgo.ApplicationCommandOption{
					{
						Name:        "resolution",
						Description: "Resolution summary or outcome recorded in the ticket logs",
						Type:        discordgo.ApplicationCommandOptionString,
						Required:    false,
					},
				},
			},
		},
	}
}

// HandleOwnerThreadCommand routes /owner-thread subcommands (create, add, remove, close).
func (h *TicketHandler) HandleOwnerThreadCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	if i.Member == nil || i.Member.User == nil || !h.isServerOwner(s, guildID, i.Member) {
		h.respondEphemeral(s, i, "⛔ Access Denied: Only **Server Owners** can create or manage private owner threads.")
		return
	}

	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		h.respondEphemeral(s, i, "Usage: `/owner-thread create | add | remove | close`")
		return
	}

	sub := cmdData.Options[0]
	switch sub.Name {
	case "create":
		h.handleOwnerThreadCreate(s, i, guildID, cmdData, sub.Options)
	case "add":
		h.handleOwnerThreadAdd(s, i, guildID, cmdData, sub.Options)
	case "remove":
		h.handleOwnerThreadRemove(s, i, guildID, cmdData, sub.Options)
	case "close":
		h.handleOwnerThreadClose(s, i, guildID, sub.Options)
	default:
		h.respondEphemeral(s, i, fmt.Sprintf("Unknown `/owner-thread` subcommand: `%s`", sub.Name))
	}
}

func (h *TicketHandler) handleOwnerThreadCreate(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID string,
	cmdData discordgo.ApplicationCommandInteractionData,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	caller := i.Member.User
	optMap := common.OptionsToMap(opts)

	var participants []*discordgo.User
	seenUsers := map[string]bool{caller.ID: true}
	for _, key := range []string{"user", "user2", "user3", "user4", "user5"} {
		if u := common.ResolveTargetUser(s, cmdData, optMap[key]); u != nil && !u.Bot && !seenUsers[u.ID] {
			seenUsers[u.ID] = true
			participants = append(participants, u)
		}
	}

	if len(participants) == 0 {
		h.respondEphemeral(s, i, "❌ Please specify at least one valid human member to add to the private owner thread.")
		return
	}

	topic := "Ticket Issue Resolution"
	if opt, ok := optMap["topic"]; ok && strings.TrimSpace(opt.StringValue()) != "" {
		topic = strings.TrimSpace(opt.StringValue())
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags: discordgo.MessageFlagsEphemeral,
		},
	})

	categoryID := h.resolveTicketCategory(s, guildID)
	botID := ""
	if s.State != nil && s.State.User != nil {
		botID = s.State.User.ID
	}

	var participantIDs []string
	var participantMentions []string
	for _, u := range participants {
		participantIDs = append(participantIDs, u.ID)
		participantMentions = append(participantMentions, fmt.Sprintf("<@%s>", u.ID))
	}

	overwrites := h.buildOwnerThreadOverwrites(s, guildID, caller.ID, participantIDs, botID)

	slugSource := topic
	if slugSource == "Ticket Issue Resolution" && len(participants) > 0 && participants[0].Username != "" {
		slugSource = participants[0].Username
	}
	cleanSlug := common.SanitizeChannelName(strings.ToLower(slugSource))
	if cleanSlug == "" {
		cleanSlug = participants[0].ID
	}
	if len(cleanSlug) > 18 {
		cleanSlug = cleanSlug[:18]
	}
	channelName := ownerThreadPrefix + cleanSlug

	createdCh, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:                 channelName,
		Type:                 discordgo.ChannelTypeGuildText,
		ParentID:             categoryID,
		PermissionOverwrites: overwrites,
		Topic: fmt.Sprintf(
			"Owner Private Thread | Created by %s (%s) | Topic: %s | Origin: %s",
			caller.Username, caller.ID, topic, i.ChannelID,
		),
	})
	if err != nil {
		h.logger.Error("failed to create temporary owner private thread", "error", err, "guild_id", guildID, "owner_id", caller.ID)
		h.sendDeferredFollowup(s, i, "❌ Failed to create private owner thread channel. Please verify bot permissions ('Manage Channels').")
		return
	}

	// Post welcome embed and Close button inside the new private owner thread
	welcomeEmbed := &discordgo.MessageEmbed{
		Title: "👑 Owner Private Ticket Resolution Thread",
		Description: fmt.Sprintf(
			"This temporary private text thread was opened by <@%s> to help sort out a ticket or community matter.\n\n"+
				"🔒 **Strict Privacy:** Only **Server Owners** and the **invited members listed below** can view or message in this thread. Regular staff, helpers, and other server members cannot see this channel.",
			caller.ID,
		),
		Color: 0x9B59B6,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Opened By (Owner)",
				Value:  fmt.Sprintf("<@%s>", caller.ID),
				Inline: true,
			},
			{
				Name:   "Invited Participants",
				Value:  strings.Join(participantMentions, ", "),
				Inline: true,
			},
			{
				Name:   "Topic / Context",
				Value:  topic,
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Temporary Private Owner Thread • Click Close Thread when resolved",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	closeRow := discordgo.ActionsRow{
		Components: []discordgo.MessageComponent{
			discordgo.Button{
				CustomID: ownerThreadCloseButtonID,
				Label:    "Close & Archive Thread",
				Style:    discordgo.DangerButton,
				Emoji:    &discordgo.ComponentEmoji{Name: "🔒"},
			},
		},
	}

	mentionUsers := append([]string{caller.ID}, participantIDs...)
	_, _ = s.ChannelMessageSendComplex(createdCh.ID, &discordgo.MessageSend{
		Content:         fmt.Sprintf("👑 <@%s> — %s", caller.ID, strings.Join(participantMentions, " ")),
		Embeds:          []*discordgo.MessageEmbed{welcomeEmbed},
		Components:      []discordgo.MessageComponent{closeRow},
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: mentionUsers},
	})

	// Log creation to the Ticket Log Channel
	h.logOwnerThreadEvent(
		s,
		guildID,
		"👑 Owner Private Thread Opened",
		fmt.Sprintf("Temporary private owner thread <#%s> (`%s`) was created.", createdCh.ID, createdCh.Name),
		0x9B59B6,
		[]*discordgo.MessageEmbedField{
			{
				Name:   "Created By (Owner)",
				Value:  fmt.Sprintf("<@%s> (`%s`)", caller.ID, caller.ID),
				Inline: true,
			},
			{
				Name:   "Origin Channel",
				Value:  fmt.Sprintf("<#%s>", i.ChannelID),
				Inline: true,
			},
			{
				Name:   "Invited Users",
				Value:  strings.Join(participantMentions, ", "),
				Inline: false,
			},
			{
				Name:   "Topic",
				Value:  topic,
				Inline: false,
			},
		},
	)

	h.sendDeferredFollowup(s, i, fmt.Sprintf(
		"✅ Created temporary private owner thread <#%s> with %s.\n*(Only Server Owners and the specified user(s) can see it; action logged to ticket logs.)*",
		createdCh.ID,
		strings.Join(participantMentions, ", "),
	))
}

func (h *TicketHandler) handleOwnerThreadAdd(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID string,
	cmdData discordgo.ApplicationCommandInteractionData,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	if !h.isOwnerPrivateThreadChannel(s, i.ChannelID) {
		h.respondEphemeral(s, i, "❌ `/owner-thread add` can only be used inside an active `#owner-thread-*` private owner thread.")
		return
	}

	optMap := common.OptionsToMap(opts)
	targetUser := common.ResolveTargetUser(s, cmdData, optMap["user"])
	if targetUser == nil || targetUser.Bot {
		h.respondEphemeral(s, i, "❌ Please specify a valid human member to add.")
		return
	}

	if err := s.ChannelPermissionSet(
		i.ChannelID,
		targetUser.ID,
		discordgo.PermissionOverwriteTypeMember,
		ownerThreadParticipantPerm,
		0,
	); err != nil {
		h.logger.Error("failed to add user to owner private thread", "channel_id", i.ChannelID, "user_id", targetUser.ID, "error", err)
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Failed to grant <@%s> access to this thread: %v", targetUser.ID, err))
		return
	}

	_, _ = s.ChannelMessageSendComplex(i.ChannelID, &discordgo.MessageSend{
		Content:         fmt.Sprintf("➕ <@%s> was added to this private owner thread by <@%s>.", targetUser.ID, i.Member.User.ID),
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{targetUser.ID}},
	})

	h.logOwnerThreadEvent(
		s,
		guildID,
		"➕ User Added to Owner Private Thread",
		fmt.Sprintf("<@%s> added <@%s> to private owner thread <#%s> (`%s`).", i.Member.User.ID, targetUser.ID, i.ChannelID, i.ChannelID),
		0x3498DB,
		[]*discordgo.MessageEmbedField{
			{
				Name:   "Added Member",
				Value:  fmt.Sprintf("<@%s> (`%s`)", targetUser.ID, targetUser.ID),
				Inline: true,
			},
			{
				Name:   "Added By (Owner)",
				Value:  fmt.Sprintf("<@%s> (`%s`)", i.Member.User.ID, i.Member.User.ID),
				Inline: true,
			},
		},
	)

	h.respondEphemeral(s, i, fmt.Sprintf("✅ Added <@%s> to <#%s>.", targetUser.ID, i.ChannelID))
}

func (h *TicketHandler) handleOwnerThreadRemove(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID string,
	cmdData discordgo.ApplicationCommandInteractionData,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	if !h.isOwnerPrivateThreadChannel(s, i.ChannelID) {
		h.respondEphemeral(s, i, "❌ `/owner-thread remove` can only be used inside an active `#owner-thread-*` private owner thread.")
		return
	}

	optMap := common.OptionsToMap(opts)
	targetUser := common.ResolveTargetUser(s, cmdData, optMap["user"])
	if targetUser == nil {
		h.respondEphemeral(s, i, "❌ Please specify a member to remove.")
		return
	}

	if err := s.ChannelPermissionDelete(i.ChannelID, targetUser.ID); err != nil {
		h.logger.Error("failed to remove user from owner private thread", "channel_id", i.ChannelID, "user_id", targetUser.ID, "error", err)
		h.respondEphemeral(s, i, fmt.Sprintf("❌ Failed to remove <@%s> from this thread: %v", targetUser.ID, err))
		return
	}

	_, _ = s.ChannelMessageSend(i.ChannelID, fmt.Sprintf("➖ <@%s> was removed from this private owner thread by <@%s>.", targetUser.ID, i.Member.User.ID))

	h.logOwnerThreadEvent(
		s,
		guildID,
		"➖ User Removed from Owner Private Thread",
		fmt.Sprintf("<@%s> removed <@%s> from private owner thread <#%s> (`%s`).", i.Member.User.ID, targetUser.ID, i.ChannelID, i.ChannelID),
		0xF59E0B,
		[]*discordgo.MessageEmbedField{
			{
				Name:   "Removed Member",
				Value:  fmt.Sprintf("<@%s> (`%s`)", targetUser.ID, targetUser.ID),
				Inline: true,
			},
			{
				Name:   "Removed By (Owner)",
				Value:  fmt.Sprintf("<@%s> (`%s`)", i.Member.User.ID, i.Member.User.ID),
				Inline: true,
			},
		},
	)

	h.respondEphemeral(s, i, fmt.Sprintf("✅ Removed <@%s> from <#%s>.", targetUser.ID, i.ChannelID))
}

func (h *TicketHandler) handleOwnerThreadClose(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID string,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	if !h.isOwnerPrivateThreadChannel(s, i.ChannelID) {
		h.respondEphemeral(s, i, "❌ `/owner-thread close` can only be used inside an active `#owner-thread-*` private owner thread.")
		return
	}

	optMap := common.OptionsToMap(opts)
	if opt, ok := optMap["resolution"]; ok && strings.TrimSpace(opt.StringValue()) != "" {
		h.executeOwnerThreadClose(s, i, guildID, i.ChannelID, i.Member.User.ID, strings.TrimSpace(opt.StringValue()), false)
		return
	}

	h.promptOwnerThreadCloseModal(s, i)
}

func (h *TicketHandler) promptOwnerThreadCloseModal(s *discordgo.Session, i *discordgo.InteractionCreate) {
	guildID := i.GuildID
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}
	if i.Member == nil || i.Member.User == nil || !h.isServerOwner(s, guildID, i.Member) {
		h.respondEphemeral(s, i, "⛔ Access Denied: Only **Server Owners** can close a private owner thread.")
		return
	}
	if !h.isOwnerPrivateThreadChannel(s, i.ChannelID) {
		h.respondEphemeral(s, i, "❌ This channel is not an active private owner thread.")
		return
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID: ownerThreadCloseModalID,
			Title:    "Close Owner Private Thread",
			Components: []discordgo.MessageComponent{
				discordgo.ActionsRow{
					Components: []discordgo.MessageComponent{
						discordgo.TextInput{
							CustomID:    "resolution_summary",
							Label:       "Resolution Summary / Outcome",
							Style:       discordgo.TextInputParagraph,
							Placeholder: "Summary of how the ticket issue was resolved...",
							Value:       "Ticket issue sorted and resolved by Server Owners.",
							Required:    true,
							MaxLength:   1000,
						},
					},
				},
			},
		},
	})
}

func (h *TicketHandler) executeOwnerThreadClose(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	guildID, channelID, closedByID, resolution string,
	fromModal bool,
) {
	if strings.TrimSpace(resolution) == "" {
		resolution = "Resolved and closed by Server Owner"
	}

	chName := channelID
	chTopic := ""
	var participantMentions []string
	if ch, err := s.Channel(channelID); err == nil && ch != nil {
		chName = ch.Name
		chTopic = ch.Topic
		for _, ow := range ch.PermissionOverwrites {
			if ow != nil && ow.Type == discordgo.PermissionOverwriteTypeMember && (ow.Allow&discordgo.PermissionViewChannel) != 0 {
				if s.State != nil && s.State.User != nil && ow.ID == s.State.User.ID {
					continue
				}
				participantMentions = append(participantMentions, fmt.Sprintf("<@%s>", ow.ID))
			}
		}
	}

	closeEmbed := &discordgo.MessageEmbed{
		Title: "🔒 Owner Private Thread Closed",
		Description: fmt.Sprintf(
			"This temporary private owner thread has been closed by <@%s>.\n\n"+
				"**Resolution:** `%s`\n\n"+
				"⏱️ *This temporary channel will be archived and deleted in 5 seconds.*",
			closedByID,
			resolution,
		),
		Color:     0xED4245,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	if fromModal {
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Embeds: []*discordgo.MessageEmbed{closeEmbed},
			},
		})
	} else {
		_, _ = s.ChannelMessageSendEmbed(channelID, closeEmbed)
		h.respondEphemeral(s, i, "✅ Owner private thread closed and logged. Deleting channel in 5 seconds.")
	}

	participantsDisplay := "Server Owners"
	if len(participantMentions) > 0 {
		participantsDisplay = strings.Join(participantMentions, ", ")
	}

	fields := []*discordgo.MessageEmbedField{
		{
			Name:   "Thread Channel",
			Value:  fmt.Sprintf("`#%s` (`%s`)", chName, channelID),
			Inline: true,
		},
		{
			Name:   "Closed By (Owner)",
			Value:  fmt.Sprintf("<@%s> (`%s`)", closedByID, closedByID),
			Inline: true,
		},
		{
			Name:   "Thread Participants",
			Value:  participantsDisplay,
			Inline: false,
		},
		{
			Name:   "Resolution Summary",
			Value:  resolution,
			Inline: false,
		},
	}
	if chTopic != "" {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "Thread Metadata",
			Value:  chTopic,
			Inline: false,
		})
	}

	h.logOwnerThreadEvent(
		s,
		guildID,
		"📋 Owner Private Thread Closed & Archived",
		fmt.Sprintf("Temporary private owner thread `#%s` (`%s`) was resolved and deleted.", chName, channelID),
		0xED4245,
		fields,
	)

	time.AfterFunc(5*time.Second, func() {
		if _, err := s.ChannelDelete(channelID); err != nil {
			h.logger.Warn("failed to auto-delete closed owner private thread", "channel_id", channelID, "error", err)
		}
	})
}

// buildOwnerThreadOverwrites builds strict permission overwrites ensuring that ONLY
// Server Owners, the specified added users, and the bot can see the thread.
// All non-owner staff, server helpers, ID checkers, and @everyone are explicitly denied ViewChannel.
func (h *TicketHandler) buildOwnerThreadOverwrites(
	s *discordgo.Session,
	guildID, creatorOwnerID string,
	participantIDs []string,
	botID string,
) []*discordgo.PermissionOverwrite {
	ownerRoleIDs, guildOwnerID := h.resolveOwnerRoleAndUserIDs(s, guildID)
	ownerRoleSet := make(map[string]bool, len(ownerRoleIDs))
	for _, rid := range ownerRoleIDs {
		ownerRoleSet[rid] = true
	}

	overwrites := []*discordgo.PermissionOverwrite{
		// 1. Hide from @everyone
		{
			ID:    guildID,
			Type:  discordgo.PermissionOverwriteTypeRole,
			Deny:  discordgo.PermissionViewChannel,
			Allow: 0,
		},
	}

	seenRoles := map[string]bool{guildID: true}

	// 2. Explicitly allow Server Owner roles
	for _, ownerRoleID := range ownerRoleIDs {
		if ownerRoleID == "" || seenRoles[ownerRoleID] {
			continue
		}
		seenRoles[ownerRoleID] = true
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:    ownerRoleID,
			Type:  discordgo.PermissionOverwriteTypeRole,
			Allow: ownerThreadOwnerPerm,
			Deny:  0,
		})
	}

	// 3. Explicitly deny ViewChannel to all non-owner Staff, Server Helper, ID Checker, and general member roles
	// so inherited permissions from the Ticket Category cannot expose this private thread to regular staff/mods.
	if h.cfg != nil {
		var denyRoles []string
		denyRoles = append(denyRoles, h.cfg.StaffRoleIDs...)
		denyRoles = append(denyRoles, h.cfg.ServerHelperRoleIDs...)
		denyRoles = append(denyRoles, h.cfg.IDCheckerRoleIDs...)
		denyRoles = append(denyRoles, h.cfg.UnverifiedRoleID, h.cfg.VerifiedRoleID, h.cfg.IDVerifiedRoleID, h.cfg.SpammerRoleID)

		for _, rid := range denyRoles {
			trimmed := strings.TrimSpace(rid)
			if trimmed == "" || seenRoles[trimmed] || ownerRoleSet[trimmed] {
				continue
			}
			seenRoles[trimmed] = true
			overwrites = append(overwrites, &discordgo.PermissionOverwrite{
				ID:    trimmed,
				Type:  discordgo.PermissionOverwriteTypeRole,
				Deny:  discordgo.PermissionViewChannel,
				Allow: 0,
			})
		}
	}

	seenMembers := make(map[string]bool)

	// 4. Allow creating Owner and Guild Owner
	for _, ownerUserID := range []string{creatorOwnerID, guildOwnerID} {
		trimmed := strings.TrimSpace(ownerUserID)
		if trimmed == "" || seenMembers[trimmed] {
			continue
		}
		seenMembers[trimmed] = true
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:    trimmed,
			Type:  discordgo.PermissionOverwriteTypeMember,
			Allow: ownerThreadOwnerPerm,
			Deny:  0,
		})
	}

	// 5. Allow each specified participant user
	for _, uid := range participantIDs {
		trimmed := strings.TrimSpace(uid)
		if trimmed == "" || seenMembers[trimmed] {
			continue
		}
		seenMembers[trimmed] = true
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:    trimmed,
			Type:  discordgo.PermissionOverwriteTypeMember,
			Allow: ownerThreadParticipantPerm,
			Deny:  0,
		})
	}

	// 6. Allow bot itself
	if botID != "" && !seenMembers[botID] {
		overwrites = append(overwrites, &discordgo.PermissionOverwrite{
			ID:    botID,
			Type:  discordgo.PermissionOverwriteTypeMember,
			Allow: ownerThreadOwnerPerm,
			Deny:  0,
		})
	}

	return overwrites
}

func (h *TicketHandler) isServerOwner(s *discordgo.Session, guildID string, member *discordgo.Member) bool {
	if member == nil {
		return false
	}
	if (member.Permissions & discordgo.PermissionAdministrator) != 0 {
		return true
	}
	ownerRoleIDs, guildOwnerID := h.resolveOwnerRoleAndUserIDs(s, guildID)
	if member.User != nil && guildOwnerID != "" && member.User.ID == guildOwnerID {
		return true
	}
	for _, mr := range member.Roles {
		for _, or := range ownerRoleIDs {
			if mr == or {
				return true
			}
		}
	}
	return false
}

func (h *TicketHandler) resolveOwnerRoleAndUserIDs(s *discordgo.Session, guildID string) ([]string, string) {
	var ownerRoles []string
	seen := make(map[string]bool)
	guildOwnerID := ""

	addRole := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ownerRoles = append(ownerRoles, id)
		}
	}

	if s != nil && s.State != nil && guildID != "" {
		if g, err := s.State.Guild(guildID); err == nil && g != nil {
			guildOwnerID = g.OwnerID
			for _, r := range g.Roles {
				if r == nil || r.ID == guildID {
					continue
				}
				if (r.Permissions&discordgo.PermissionAdministrator) != 0 || isOwnerRoleName(r.Name) {
					addRole(r.ID)
				}
			}
		}
	}

	if h.cache != nil {
		for _, rIdAndName := range []string{"owner", "owners", "server owner", "server owners", "co-owner", "co-owners"} {
			if id, ok := h.cache.GetRoleID(rIdAndName); ok {
				addRole(id)
			}
		}
	}

	if s != nil && guildID != "" && len(ownerRoles) == 0 {
		if roles, err := s.GuildRoles(guildID); err == nil {
			for _, r := range roles {
				if r == nil || r.ID == guildID {
					continue
				}
				if (r.Permissions&discordgo.PermissionAdministrator) != 0 || isOwnerRoleName(r.Name) {
					addRole(r.ID)
				}
			}
		}
	}

	return ownerRoles, guildOwnerID
}

func isOwnerRoleName(name string) bool {
	norm := strings.ToLower(strings.TrimSpace(name))
	norm = strings.ReplaceAll(norm, "_", " ")
	norm = strings.ReplaceAll(norm, "-", " ")
	norm = strings.Join(strings.Fields(norm), " ")
	switch norm {
	case "owner", "owners", "server owner", "server owners", "co owner", "co owners", "founder", "founders":
		return true
	}
	return strings.Contains(norm, "owner")
}

func (h *TicketHandler) isOwnerPrivateThreadChannel(s *discordgo.Session, channelID string) bool {
	if strings.TrimSpace(channelID) == "" || s == nil {
		return false
	}
	if ch, err := s.Channel(channelID); err == nil && ch != nil {
		lowerName := strings.ToLower(strings.TrimSpace(ch.Name))
		if strings.HasPrefix(lowerName, ownerThreadPrefix) {
			return true
		}
		if strings.Contains(strings.ToLower(ch.Topic), "owner private thread") {
			return true
		}
	}
	return false
}

func (h *TicketHandler) logOwnerThreadEvent(
	s *discordgo.Session,
	guildID, title, description string,
	color int,
	fields []*discordgo.MessageEmbedField,
) {
	if s == nil {
		return
	}
	logChannelID := h.resolveLogChannel(s, guildID)
	if logChannelID == "" && h.cfg != nil {
		logChannelID = h.cfg.StaffAlertChannelID
	}
	if logChannelID == "" {
		return
	}

	embed := &discordgo.MessageEmbed{
		Title:       title,
		Description: description,
		Color:       color,
		Fields:      fields,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Owner Private Thread Audit Log",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_, _ = s.ChannelMessageSendEmbed(logChannelID, embed)
}
