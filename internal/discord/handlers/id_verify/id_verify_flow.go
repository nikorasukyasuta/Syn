package id_verify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/verify"
	"syn/internal/domain"
)

func (h *IDVerifyHandler) processStartVerification(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Member == nil || i.Member.User == nil {
		return
	}
	caller := i.Member.User
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Immediately defer interaction response to prevent Discord 3-second timeout
	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags: discordgo.MessageFlagsEphemeral,
		},
	})

	guildID := i.GuildID
	if guildID == "" {
		guildID = h.cfg.GuildID
	}

	// 2. Check if user already has an open pending ID verification request (users who are already verified are still allowed to open a ticket)
	existingReq, err := h.svc.CheckCanOpenRequest(ctx, guildID, caller.ID)
	if errors.Is(err, domain.ErrIDVerifyRequestAlreadyOpen) && existingReq != nil {
		h.sendDeferredFollowup(s, i, fmt.Sprintf(
			"⚠️ You already have an open 18+ ID verification session in <#%s>. Please upload your verification photo there.",
			existingReq.ChannelID,
		))
		return
	}
	if err != nil {
		h.logger.Error("error validating ID verification eligibility", "error", err, "user_id", caller.ID)
		h.sendDeferredFollowup(s, i, "❌ An error occurred while validating your verification status. Please try again.")
		return
	}

	// 3. Resolve parent category
	categoryID := h.resolveVerificationCategory(s, guildID)

	// 4. Construct permission overwrites: Server Staff + Server Helpers + ID Reviewers + Applicant + Bot
	botID := ""
	if s.State != nil && s.State.User != nil {
		botID = s.State.User.ID
	}
	reviewerRoleIDs := h.resolveReviewerRoleIDs(s, guildID)
	overwrites := h.buildChannelOverwritesWithRoles(guildID, caller.ID, botID, reviewerRoleIDs)

	// 5. Generate sanitized channel name
	cleanName := common.SanitizeChannelName(strings.ToLower(caller.Username))
	if cleanName == "" {
		cleanName = caller.ID
	}
	if len(cleanName) > 15 {
		cleanName = cleanName[:15]
	}
	channelName := fmt.Sprintf("id-verify-%s", cleanName)

	// 6. Create private ID verification channel
	createdChannel, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:                 channelName,
		Type:                 discordgo.ChannelTypeGuildText,
		ParentID:             categoryID,
		PermissionOverwrites: overwrites,
		Topic:                fmt.Sprintf("18+ ID Verification for %s (%s) — Staff, Helpers & ID Reviewers", caller.Username, caller.ID),
	})
	if err != nil {
		h.logger.Error("failed to create ID verification channel", "error", err, "guild_id", guildID, "user_id", caller.ID)
		h.sendDeferredFollowup(s, i, "❌ Failed to create private verification channel. Please verify bot permissions ('Manage Channels').")
		return
	}

	// 7. Record request in database
	req, err := h.svc.CreateRequest(ctx, guildID, createdChannel.ID, caller.ID)
	if err != nil {
		h.logger.Error("failed to record ID verification request in DB", "error", err, "channel_id", createdChannel.ID)
		_, _ = s.ChannelDelete(createdChannel.ID)
		h.sendDeferredFollowup(s, i, "❌ Database error creating verification session. Please contact staff.")
		return
	}

	// 8. Post instructions embed and reviewer buttons in the new channel
	h.sendVerificationChannelWelcome(s, createdChannel.ID, caller.ID, req, reviewerRoleIDs)

	// 9. Notify user ephemerally
	h.sendDeferredFollowup(s, i, fmt.Sprintf("🪪 Your private **18+ ID Verification** channel has been opened: <#%s>", createdChannel.ID))
}

func (h *IDVerifyHandler) executeApprove(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	targetUserID, channelID, notes string,
	fromButton bool,
) {
	// Immediately acknowledge the interaction as deferred so Discord's strict 3-second
	// interaction timeout never drops the ticket response while roles/welcome messages are sent.
	h.deferEphemeral(s, i)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	guildID := i.GuildID
	if guildID == "" {
		guildID = h.cfg.GuildID
	}

	// If targetUserID was not provided, attempt to resolve it from the channel's active request
	if targetUserID == "" && channelID != "" {
		if req, err := h.svc.GetRequestByChannel(ctx, guildID, channelID); err == nil && req != nil {
			targetUserID = req.UserID
		}
	}

	if targetUserID == "" {
		h.finishDeferredEphemeral(s, i, "❌ Please specify a `member` or run `/id-verify approve` inside an active `id-verify-*` channel.")
		return
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(targetUserID)
		defer unlock()
	}

	ver, req, err := h.svc.Approve(ctx, guildID, i.Member.User.ID, i.Member.Roles, targetUserID, channelID, notes)
	if err != nil {
		if errors.Is(err, domain.ErrIDVerifyAlreadyReviewed) {
			h.finishDeferredEphemeral(s, i, "⚠️ This ID verification request has already been reviewed.")
			return
		}
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Approval failed: %v", err))
		return
	}

	// Immediately disable the ticket's review buttons so reviewers cannot accidentally double-click
	// while roles and the #general welcome post are being sent.
	if fromButton && i.Message != nil && i.Message.ID != "" {
		h.disableTicketPanelButtons(s, i.ChannelID, i.Message, ver.DiscordUserID)
	}

	if h.verifyHandler != nil {
		// Execute the exact /verify-member role & welcome workflow (removes Unverified, grants IDVerified,
		// syncs Kink Utopia Community Level roles, and posts a deduplicated welcome message in #general).
		if _, vErr := h.verifyHandler.SyncVerifiedMemberRolesAndWelcome(ctx, s, guildID, ver.DiscordUserID, true); vErr != nil {
			h.finishDeferredEphemeral(s, i, fmt.Sprintf("⚠️ %v", vErr))
			return
		}
		if h.cfg != nil && h.cfg.VerifiedRoleID != "" && h.cfg.VerifiedRoleID != h.idVerifiedRoleID() {
			if aErr := s.GuildMemberRoleAdd(guildID, ver.DiscordUserID, h.cfg.VerifiedRoleID); aErr != nil {
				h.logger.Warn("optional secondary verified_role_id could not be assigned on ID approve",
					"guild_id", guildID,
					"user_id", ver.DiscordUserID,
					"role_id", h.cfg.VerifiedRoleID,
					"error", aErr,
				)
			}
		}
	} else {
		// 1. Remove Unverified role
		if h.cfg.UnverifiedRoleID != "" {
			if rErr := s.GuildMemberRoleRemove(guildID, ver.DiscordUserID, h.cfg.UnverifiedRoleID); rErr != nil {
				h.logger.Warn("failed to remove unverified role on ID approve",
					"guild_id", guildID,
					"user_id", ver.DiscordUserID,
					"error", rErr,
				)
			}
		}

		// 2. Grant dedicated 18+ ID Verified role (primary verified role)
		idRoleID := h.idVerifiedRoleID()
		if idRoleID != "" {
			if aErr := s.GuildMemberRoleAdd(guildID, ver.DiscordUserID, idRoleID); aErr != nil {
				h.logger.Error("failed to assign ID verified role on ID approve",
					"guild_id", guildID,
					"user_id", ver.DiscordUserID,
					"role_id", idRoleID,
					"error", aErr,
				)
				h.finishDeferredEphemeral(s, i, "⚠️ Database updated, but failed to assign Discord ID Verified role. Check bot role hierarchy.")
				return
			}
		}

		// 3. Best-effort assign optional secondary VerifiedRoleID if distinct
		if h.cfg.VerifiedRoleID != "" && h.cfg.VerifiedRoleID != idRoleID {
			if aErr := s.GuildMemberRoleAdd(guildID, ver.DiscordUserID, h.cfg.VerifiedRoleID); aErr != nil {
				h.logger.Warn("optional secondary verified_role_id could not be assigned on ID approve",
					"guild_id", guildID,
					"user_id", ver.DiscordUserID,
					"role_id", h.cfg.VerifiedRoleID,
					"error", aErr,
				)
			}
		}

		// 4. Synchronize any Level 2+ community roles the member has unlocked with points
		h.syncMemberPointsRoles(ctx, s, guildID, ver.DiscordUserID)

		// 5. Post welcome message in #general pointing toward #more-kink-roles and #about-me
		rolesChannelID := ""
		if h.cfg != nil {
			rolesChannelID = h.cfg.RolesChannelID
		}
		verify.PostGeneralWelcomeMessage(s, h.cache, guildID, ver.DiscordUserID, rolesChannelID, h.logger)
	}

	reviewNotes := notes
	if req != nil && req.ReviewReason != "" {
		reviewNotes = req.ReviewReason
	}

	// 4. Log approval to staff log channel
	h.logIDVerifyEvent(s, guildID, "✅ 18+ ID Verification Approved", 0x2ECC71, ver.DiscordUserID, i.Member.User.ID, reviewNotes)

	// 5. If associated with an id-verify channel, notify directly in the ticket channel and purge in 5 seconds
	if req != nil && req.ChannelID != "" {
		approveEmbed := &discordgo.MessageEmbed{
			Title: "✅ 18+ ID Verification Approved",
			Description: fmt.Sprintf(
				"<@%s> has been verified as **18+** by <@%s> and granted the **Verified** and **ID Verified** roles!\n\n"+
					"🔒 *For your privacy, this channel and all uploaded ID images will be permanently deleted in 5 seconds.*",
				ver.DiscordUserID,
				i.Member.User.ID,
			),
			Color:     0x2ECC71,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}

		if _, sendErr := s.ChannelMessageSendEmbed(req.ChannelID, approveEmbed); sendErr != nil {
			h.logger.Warn("failed to post approval confirmation embed in ID verification channel", "channel_id", req.ChannelID, "error", sendErr)
		}

		h.finishDeferredEphemeral(s, i, fmt.Sprintf(
			"✅ Approved 18+ ID verification for <@%s> (granted Verified & ID Verified roles). <#%s> will be permanently deleted in 5 seconds.",
			ver.DiscordUserID,
			req.ChannelID,
		))

		chToDelete := req.ChannelID
		time.AfterFunc(5*time.Second, func() {
			if _, err := s.ChannelDelete(chToDelete); err != nil {
				h.logger.Warn("failed to auto-delete approved ID verification channel", "channel_id", chToDelete, "error", err)
			}
		})
		return
	}

	h.finishDeferredEphemeral(s, i, fmt.Sprintf("✅ Successfully approved 18+ ID verification for <@%s> and granted the Verified and ID Verified roles.", ver.DiscordUserID))
}

// CompletePendingTicketFromVerifyCommand is invoked when /verify-member is executed so that if the
// verified member has an active pending 18+ ID verification ticket channel, that ticket is also
// marked approved, logged to the ticket log channel, notified, and auto-deleted in 5 seconds.
func (h *IDVerifyHandler) CompletePendingTicketFromVerifyCommand(
	ctx context.Context,
	s *discordgo.Session,
	guildID, channelID, actorID string,
	actorRoles []string,
	targetUserID string,
) {
	if h == nil || h.svc == nil || s == nil {
		return
	}
	if guildID == "" && h.cfg != nil {
		guildID = h.cfg.GuildID
	}

	_, req, err := h.svc.Approve(ctx, guildID, actorID, actorRoles, targetUserID, channelID, "Approved via /verify-member")
	if err != nil || req == nil || req.ChannelID == "" {
		return
	}

	h.logIDVerifyEvent(s, guildID, "✅ 18+ ID Verification Approved", 0x2ECC71, targetUserID, actorID, req.ReviewReason)

	approveEmbed := &discordgo.MessageEmbed{
		Title: "✅ 18+ ID Verification Approved",
		Description: fmt.Sprintf(
			"<@%s> has been verified as **18+** by <@%s> and granted the **Verified** and **ID Verified** roles!\n\n"+
				"🔒 *For your privacy, this channel and all uploaded ID images will be permanently deleted in 5 seconds.*",
			targetUserID,
			actorID,
		),
		Color:     0x2ECC71,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	_, _ = s.ChannelMessageSendEmbed(req.ChannelID, approveEmbed)

	chToDelete := req.ChannelID
	time.AfterFunc(5*time.Second, func() {
		if _, err := s.ChannelDelete(chToDelete); err != nil {
			h.logger.Warn("failed to auto-delete approved ID verification channel", "channel_id", chToDelete, "error", err)
		}
	})
}

func (h *IDVerifyHandler) executeDeny(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	targetUserID, channelID, reason string,
	fromModal bool,
) {
	h.deferEphemeral(s, i)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	guildID := i.GuildID
	if guildID == "" {
		guildID = h.cfg.GuildID
	}

	req, err := h.svc.Deny(ctx, guildID, i.Member.User.ID, i.Member.Roles, targetUserID, channelID, reason)
	if err != nil {
		if errors.Is(err, domain.ErrIDVerifyRequestNotFound) {
			h.finishDeferredEphemeral(s, i, "❌ No active pending ID verification request found for this channel or member.")
			return
		}
		if errors.Is(err, domain.ErrIDVerifyAlreadyReviewed) {
			h.finishDeferredEphemeral(s, i, "⚠️ This ID verification request has already been reviewed.")
			return
		}
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Denial failed: %v", err))
		return
	}

	// Log denial to staff log channel
	h.logIDVerifyEvent(s, guildID, "❌ 18+ ID Verification Denied", 0xE74C3C, req.UserID, i.Member.User.ID, req.ReviewReason)

	denyEmbed := &discordgo.MessageEmbed{
		Title: "❌ 18+ ID Verification Denied",
		Description: fmt.Sprintf(
			"The ID verification request for <@%s> was denied by <@%s>.\n\n"+
				"**Reason:** %s\n\n"+
				"🔒 *This channel and any uploaded photos will be permanently deleted in 5 seconds.*",
			req.UserID,
			i.Member.User.ID,
			req.ReviewReason,
		),
		Color:     0xE74C3C,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	if _, sendErr := s.ChannelMessageSendEmbed(req.ChannelID, denyEmbed); sendErr != nil {
		h.logger.Warn("failed to post denial confirmation embed in ID verification channel", "channel_id", req.ChannelID, "error", sendErr)
	}
	h.finishDeferredEphemeral(s, i, fmt.Sprintf("✅ Denied ID verification for <@%s>. <#%s> will be permanently deleted in 5 seconds.", req.UserID, req.ChannelID))

	chToDelete := req.ChannelID
	time.AfterFunc(5*time.Second, func() {
		if _, err := s.ChannelDelete(chToDelete); err != nil {
			h.logger.Warn("failed to auto-delete denied ID verification channel", "channel_id", chToDelete, "error", err)
		}
	})
}

func (h *IDVerifyHandler) deferEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if s == nil || i == nil || i.Interaction == nil {
		return
	}
	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags: discordgo.MessageFlagsEphemeral,
		},
	})
}

func (h *IDVerifyHandler) finishDeferredEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, message string) {
	if s == nil || i == nil || i.Interaction == nil {
		return
	}
	msg := message
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
		Content: &msg,
	}); err != nil {
		_, _ = s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Content: message,
			Flags:   discordgo.MessageFlagsEphemeral,
		})
	}
}

func (h *IDVerifyHandler) disableTicketPanelButtons(s *discordgo.Session, channelID string, msg *discordgo.Message, userID string) {
	if s == nil || channelID == "" || msg == nil || msg.ID == "" {
		return
	}
	disabledControls := []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: "btn_id_verify_approve:" + userID,
					Label:    "Approved",
					Style:    discordgo.SuccessButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "✅"},
					Disabled: true,
				},
				discordgo.Button{
					CustomID: "btn_id_verify_deny:" + userID,
					Label:    "Deny",
					Style:    discordgo.DangerButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "❌"},
					Disabled: true,
				},
				discordgo.Button{
					CustomID: "btn_id_verify_status:" + userID,
					Label:    "Status",
					Style:    discordgo.SecondaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🔍"},
					Disabled: true,
				},
				discordgo.Button{
					CustomID: "btn_id_verify_revoke:" + userID,
					Label:    "Revoke (18+)",
					Style:    discordgo.SecondaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🚫"},
					Disabled: true,
				},
			},
		},
	}
	_, _ = s.ChannelMessageEditComplex(&discordgo.MessageEdit{
		Channel:    channelID,
		ID:         msg.ID,
		Components: &disabledControls,
	})
}

func (h *IDVerifyHandler) promptDenyModal(s *discordgo.Session, i *discordgo.InteractionCreate, targetUserID string) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID: "modal_id_verify_deny:" + targetUserID,
			Title:    "Deny 18+ ID Verification",
			Components: []discordgo.MessageComponent{
				discordgo.ActionsRow{
					Components: []discordgo.MessageComponent{
						discordgo.TextInput{
							CustomID:    "deny_reason",
							Label:       "Reason for Denial",
							Style:       discordgo.TextInputParagraph,
							Placeholder: "e.g. DOB was unreadable, missing handwritten username/date note...",
							Required:    true,
							MaxLength:   500,
						},
					},
				},
			},
		},
	})
	if err != nil {
		h.logger.Error("failed to display ID verification deny modal", "error", err)
	}
}

func (h *IDVerifyHandler) sendVerificationChannelWelcome(
	s *discordgo.Session,
	channelID, userID string,
	req *domain.IDVerificationRequest,
	reviewerRoleIDs []string,
) {
	embed := &discordgo.MessageEmbed{
		Title: "🪪  18+ Age & ID Verification Session",
		Description: fmt.Sprintf(
			"Welcome <@%s>!\n\n"+
				"To complete your **18+ Age Verification** and unlock adult community channels, please upload **clear photo(s)** containing:\n\n"+
				"1️⃣ **Government-Issued Photo ID**\n"+
				"   • Your **Date of Birth (DOB)** must be fully legible.\n"+
				"   • *For your privacy, feel free to blur or cover your full name, home address, document number, and portrait photo — we only verify your DOB.*\n\n"+
				"2️⃣ **Physical Handwritten Note**\n"+
				"   • A real paper note placed next to your ID displaying:\n"+
				"     ↳ Your Discord Username (`<@%s>`)\n"+
				"     ↳ Today's Date\n\n"+
				"3️⃣ **Selfie with ID**\n"+
				"   • A clear photo of you holding your physical government-issued ID next to your face.\n\n"+
				"━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n"+
				"🔒 **Zero Data Retention Guarantee**\n"+
				"This channel is strictly isolated to you and authorized reviewers. Once approved or closed, **this channel and all uploaded images are permanently deleted**."+
				"If you wish to ID verify with a specific reviewer for comfort, please inform us and we will do our best to ensure your request is honored.",
			userID, userID,
		),
		Color: 0x5865F2,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Applicant",
				Value:  fmt.Sprintf("<@%s>", userID),
				Inline: true,
			},
			{
				Name:   "Status",
				Value:  "🟡 Pending Review",
				Inline: true,
			},
			{
				Name:   "Reviewer Actions",
				Value:  "Authorized reviewers: click **Approve** or **Deny** below to conclude the session.",
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Security Suite • 18+ ID Verification • Zero Image Retention",
		},
		Timestamp: req.CreatedAt.Format(time.RFC3339),
	}

	staffControls := discordgo.ActionsRow{
		Components: []discordgo.MessageComponent{
			discordgo.Button{
				CustomID: "btn_id_verify_approve:" + userID,
				Label:    "Approve (18+)",
				Style:    discordgo.SuccessButton,
				Emoji:    &discordgo.ComponentEmoji{Name: "✅"},
			},
			discordgo.Button{
				CustomID: "btn_id_verify_deny:" + userID,
				Label:    "Deny",
				Style:    discordgo.DangerButton,
				Emoji:    &discordgo.ComponentEmoji{Name: "❌"},
			},
			discordgo.Button{
				CustomID: "btn_id_verify_status:" + userID,
				Label:    "Status",
				Style:    discordgo.SecondaryButton,
				Emoji:    &discordgo.ComponentEmoji{Name: "🔍"},
			},
			discordgo.Button{
				CustomID: "btn_id_verify_revoke:" + userID,
				Label:    "Revoke (18+)",
				Style:    discordgo.SecondaryButton,
				Emoji:    &discordgo.ComponentEmoji{Name: "🚫"},
			},
		},
	}

	var rolePings strings.Builder
	for _, roleID := range reviewerRoleIDs {
		if roleID != "" {
			rolePings.WriteString(fmt.Sprintf("<@&%s> ", roleID))
		}
	}
	content := strings.TrimSpace(fmt.Sprintf("<@%s> %s", userID, strings.TrimSpace(rolePings.String())))

	_, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:    content,
		Embeds:     []*discordgo.MessageEmbed{embed},
		Components: []discordgo.MessageComponent{staffControls},
	})
	if err != nil {
		h.logger.Error("failed to post welcome message to ID verification channel", "channel_id", channelID, "error", err)
	}
}

// BuildIDVerifyPanelEmbed generates the persistent 18+ ID Verification panel embed.
func BuildIDVerifyPanelEmbed() *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title: "🪪  18+ Age & ID Verification",
		Description: "Welcome! This server hosts adult community spaces that require **18+ Age Verification**.\n\n" +
			"**Verification Requirements:**\n" +
			"• **Government-Issued Photo ID** *(DOB visible; name, address, and document # can be blurred)*\n" +
			"• **Handwritten Note** with your Discord username & today's date next to your ID\n" +
			"• **Selfie with ID** holding your physical government-issued ID\n\n" +
			"**Privacy Assurance:**\n" +
			"Your submission is conducted in a private channel visible only to you and authorized staff. Upon review, **all images and the channel are permanently deleted**.",
		Color: 0x5865F2,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Security Suite • Zero ID Image Retention",
		},
	}
}

// BuildIDVerifyPanelButtons generates the interactive button row for the 18+ ID Verification panel.
func BuildIDVerifyPanelButtons() []discordgo.MessageComponent {
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: "btn_id_verify_start",
					Label:    "Start 18+ ID Verification",
					Style:    discordgo.PrimaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🪪"},
				},
			},
		},
	}
}

