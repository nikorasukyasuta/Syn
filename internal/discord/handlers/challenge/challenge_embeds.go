package challenge

import (
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// BuildChallengeGuideEmbed builds the pinned How-to-Participate & Points Guide that lives
// at the top of the Daily Prompts channel / Forum.
func BuildChallengeGuideEmbed(ch *domain.TaskingChallenge, pointsChannelRef string, submissionsIsForum bool) *discordgo.MessageEmbed {
	if ch == nil {
		return &discordgo.MessageEmbed{Title: "⛓️ Tasking Challenge Guide", Color: 0x9B59B6}
	}

	roleRef := fmt.Sprintf("**%s**", domain.DefaultChallengeCompletionRoleName)
	if ch.CompletionRoleID != "" {
		roleRef = fmt.Sprintf("<@&%s>", ch.CompletionRoleID)
	}

	dailyPts := ch.DailyPoints
	if dailyPts <= 0 {
		dailyPts = domain.DefaultChallengeDailyPoints
	}
	bonusPts := ch.CompletionBonusPoints
	if bonusPts <= 0 {
		bonusPts = domain.DefaultChallengeCompletionBonus
	}
	totalDays := ch.TotalDays
	if totalDays <= 0 {
		totalDays = domain.DefaultChallengeTotalDays
	}
	maxDailyPts := dailyPts * totalDays
	maxTotalPts := maxDailyPts + bonusPts

	windowDays := ch.WindowDays
	if windowDays < 1 {
		windowDays = domain.DefaultChallengeWindowDays
	}

	windowPolicy := fmt.Sprintf(
		"⏳ **Rolling %d-Day Submission Window**: Each daily task stays open for **%d days** after it is posted. *(Admins may enable Catch-Up Mode later in the challenge so earlier unlocked days can be completed.)*",
		windowDays, windowDays,
	)
	if ch.CatchupEnabled {
		windowPolicy = "🔓 **Catch-Up Mode is ENABLED!** You may submit for **any previously unlocked day** using that day's code."
	}

	scheduleLine := "📅 Daily tasks will post automatically once Staff starts the schedule."
	if ch.PostTime != "" && ch.Timezone != "" {
		scheduleLine = fmt.Sprintf("📅 A new task photo & daily code posts every day at **`%s` (%s)** in this channel.", ch.PostTime, ch.Timezone)
	}

	sampleCode := domain.DefaultChallengeDayCode(ch.CodePrefix, 1)
	howToSteps := fmt.Sprintf(
		"**1.** Check the daily task photo posted here in <#%s> and note its **Daily Code** (e.g. `%s`).\n"+
			"**2.** Complete the task safely and consensually within your personal limits.\n"+
			"**3.** Post your submission in <#%s> (**Challenge Zone**) **starting your message with the Daily Code** (example: `%s Here is my submission!` + any proof/photo).\n"+
			"**4.** The bot will immediately open a **Discussion Thread** on your post and place a **Staff Review Card** right underneath confirming your submission was received.\n"+
			"**5.** Once a Staff member approves your submission, your points and day completion are credited automatically! *(There is no staff review time limit — even if reviewed later, your submission still counts.)*",
		ch.PromptsChannelID, sampleCode, ch.SubmissionsChannelID, sampleCode,
	)
	if submissionsIsForum {
		howToSteps = fmt.Sprintf(
			"**1.** Check the daily task post in <#%s> and note its **Daily Code** (e.g. `%s`).\n"+
				"**2.** Complete the task safely and consensually within your personal limits.\n"+
				"**3.** Create a **new Forum Post** in <#%s> **starting your post title or message with the Daily Code** (example: `%s My Day 1 Submission` + any proof/photo).\n"+
				"**4.** Your Forum Post automatically becomes your **Discussion Thread**, and the bot will immediately reply inside it confirming your submission is queued for **Staff Review**.\n"+
				"**5.** Once a Staff member approves your submission, your points and day completion are credited automatically! *(There is no staff review time limit — even if reviewed later, your submission still counts.)*",
			ch.PromptsChannelID, sampleCode, ch.SubmissionsChannelID, sampleCode,
		)
	}

	pointsWhere := "All points earned here are automatically credited to your **Kink Utopia Community Points & Level** balance (check `/points` anytime)."
	if pointsChannelRef != "" {
		pointsWhere = fmt.Sprintf(
			"All points earned here are automatically credited to your **Kink Utopia Community Points & Level** balance — see %s or run `/points` to view level unlocks and additional ways to earn points.",
			pointsChannelRef,
		)
	}

	return &discordgo.MessageEmbed{
		Title: fmt.Sprintf("🌙⛓️ %s — How to Participate & Earn Points", ch.Title),
		Description: fmt.Sprintf(
			"Welcome to the **%s**! Complete **%d daily tasks** throughout the month to earn Community Points and unlock %s.\n\n"+
				"%s",
			ch.Title, totalDays, roleRef, scheduleLine,
		),
		Color: 0x9B59B6,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "📋 How to Participate (Step-by-Step)",
				Value:  howToSteps,
				Inline: false,
			},
			{
				Name:   "⏰ Submission Window & Resubmissions",
				Value:  windowPolicy + "\n• Each member is tracked **individually**.\n• If a submission is denied by Staff, you'll see the reason and **may resubmit** while the day is open.",
				Inline: false,
			},
			{
				Name: "✨ Where & How Points Are Earned",
				Value: fmt.Sprintf(
					"• **Daily Task Approved:** **`+%d points`** per day (up to **`%d points`** across %d days)\n"+
						"• **Full %d-Day Completion Bonus:** **`+%d bonus points`** + immediate %s role!\n"+
						"• **Total Possible Reward:** **`%d points`** + %s\n\n%s",
					dailyPts, maxDailyPts, totalDays,
					totalDays, bonusPts, roleRef,
					maxTotalPts, roleRef,
					pointsWhere,
				),
				Inline: false,
			},
			{
				Name: "🔍 Useful Commands",
				Value: fmt.Sprintf("• `/challenge progress` — View your %d-day completion grid, pending reviews, and points earned\n", totalDays) +
					"• `/challenge leaderboard` — See the top participants\n" +
					"• `/points` — View your overall Kink Utopia Community Level & points balance",
				Inline: false,
			},
			{
				Name:  "❤️ Consent & Safety Reminder",
				Value: "Participation is always consensual. Never exceed your hard limits, respect all server rules, and use `/red` or 🛑 if you ever need support.",
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %s • %d Days", ch.Title, totalDays),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildDailyPromptEmbed builds the daily task prompt embed posted in the Daily Prompts channel / Forum.
func BuildDailyPromptEmbed(
	ch *domain.TaskingChallenge,
	day *domain.TaskingChallengeDay,
	attachmentFilename string,
	imageURL string,
	postedAt time.Time,
	submissionsIsForum bool,
) *discordgo.MessageEmbed {
	title := fmt.Sprintf("⛓️ %s — Day %d of %d", ch.Title, day.DayNumber, ch.TotalDays)
	if strings.TrimSpace(day.Title) != "" && !strings.EqualFold(strings.TrimSpace(day.Title), fmt.Sprintf("Day %d Task", day.DayNumber)) {
		title = fmt.Sprintf("⛓️ Day %d of %d — %s", day.DayNumber, ch.TotalDays, day.Title)
	}

	var desc strings.Builder
	if strings.TrimSpace(day.Description) != "" {
		desc.WriteString(strings.TrimSpace(day.Description))
		desc.WriteString("\n\n")
	}
	if submissionsIsForum {
		desc.WriteString(fmt.Sprintf(
			"🔑 **Daily Submission Code:** `%s`\n"+
				"📥 **Submit In:** Create a new **Forum Post** in <#%s>\n"+
				"📝 **How to Submit:** Start your Forum Post **title or message** with **`%s`** (e.g. `%s Completed!` + photo/details).",
			day.Code, ch.SubmissionsChannelID, day.Code, day.Code,
		))
	} else {
		desc.WriteString(fmt.Sprintf(
			"🔑 **Daily Submission Code:** `%s`\n"+
				"📥 **Submit In:** <#%s> (**Challenge Zone**)\n"+
				"📝 **How to Submit:** Start your message with **`%s`** (e.g. `%s Completed!` + photo/details).",
			day.Code, ch.SubmissionsChannelID, day.Code, day.Code,
		))
	}

	windowDays := ch.WindowDays
	if windowDays < 1 {
		windowDays = domain.DefaultChallengeWindowDays
	}
	windowText := fmt.Sprintf("Open for **%d days** (closes <t:%d:R>)", windowDays, postedAt.Add(time.Duration(windowDays)*24*time.Hour).Unix())
	if ch.CatchupEnabled {
		windowText = "🔓 Catch-Up Mode active (open until challenge ends)"
	}

	embed := &discordgo.MessageEmbed{
		Title:       title,
		Description: desc.String(),
		Color:       0xE91E63,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Daily Code",
				Value:  fmt.Sprintf("`%s`", day.Code),
				Inline: true,
			},
			{
				Name:   "Reward on Approval",
				Value:  fmt.Sprintf("`+%d pts`", ch.DailyPoints),
				Inline: true,
			},
			{
				Name:   "Submission Window",
				Value:  windowText,
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %s • Day %d/%d • Code: %s", ch.Title, day.DayNumber, ch.TotalDays, day.Code),
		},
		Timestamp: postedAt.UTC().Format(time.RFC3339),
	}

	if attachmentFilename != "" {
		embed.Image = &discordgo.MessageEmbedImage{URL: "attachment://" + attachmentFilename}
	} else if imageURL != "" {
		embed.Image = &discordgo.MessageEmbedImage{URL: imageURL}
	}

	return embed
}

// BuildSubmissionAcceptedEmbed builds the immediate receipt embed posted right after a member submits.
func BuildSubmissionAcceptedEmbed(
	ch *domain.TaskingChallenge,
	sub *domain.TaskingChallengeSubmission,
	threadID string,
) *discordgo.MessageEmbed {
	threadField := "*Discussion thread created on your post*"
	if threadID != "" {
		threadField = fmt.Sprintf("<#%s>", threadID)
	}

	dailyPts := ch.DailyPoints
	if dailyPts <= 0 {
		dailyPts = domain.DefaultChallengeDailyPoints
	}

	return &discordgo.MessageEmbed{
		Title: fmt.Sprintf("📬 Submission Accepted for Review • Day %d (`%s`)", sub.DayNumber, sub.Code),
		Description: fmt.Sprintf(
			"Thank you <@%s>! Your submission for **Day %d** of the **%s** has been accepted and queued for review by the **Staff team**.\n\n"+
				"Once approved by Staff, you will receive **`+%d points`** and **Day %d** will be marked complete on your personal tracker.",
			sub.UserID, sub.DayNumber, ch.Title, dailyPts, sub.DayNumber,
		),
		Color: 0xF1C40F, // Gold/Amber pending review
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Submitted By",
				Value:  fmt.Sprintf("<@%s>", sub.UserID),
				Inline: true,
			},
			{
				Name:   "Day / Code",
				Value:  fmt.Sprintf("Day **%d / %d** (`%s`)", sub.DayNumber, ch.TotalDays, sub.Code),
				Inline: true,
			},
			{
				Name:   "Status",
				Value:  "🟡 Pending Staff Review",
				Inline: true,
			},
			{
				Name:   "💬 Discussion Thread",
				Value:  threadField,
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Staff Only: Click Approve or Deny below • Submission %s", shortChallengeID(sub.ID)),
		},
		Timestamp: sub.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// BuildSubmissionReviewComponents builds the Green Approve and Red Deny staff-only buttons.
func BuildSubmissionReviewComponents(submissionID string, disabled bool) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: ChallengeApproveButtonPrefix + submissionID,
					Label:    "Approve (+5 pts)",
					Style:    discordgo.SuccessButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "✅"},
					Disabled: disabled,
				},
				discordgo.Button{
					CustomID: ChallengeDenyButtonPrefix + submissionID,
					Label:    "Deny",
					Style:    discordgo.DangerButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "❌"},
					Disabled: disabled,
				},
			},
		},
	}
}

// BuildSubmissionReviewedEmbed builds the updated embed after Staff approves or denies a submission.
func BuildSubmissionReviewedEmbed(res *domain.ChallengeReviewResult) *discordgo.MessageEmbed {
	ch := res.Challenge
	sub := res.Submission

	threadField := "*See original post*"
	if sub.ThreadID != "" {
		threadField = fmt.Sprintf("<#%s>", sub.ThreadID)
	}

	if sub.Status == domain.ChallengeSubmissionApproved {
		extra := ""
		if res.JustCompletedAll {
			roleMention := fmt.Sprintf("**%s**", domain.DefaultChallengeCompletionRoleName)
			if ch.CompletionRoleID != "" {
				roleMention = fmt.Sprintf("<@&%s>", ch.CompletionRoleID)
			}
			extra = fmt.Sprintf(
				"\n\n🏆 **ALL %d DAYS COMPLETED!** Awarded **`+%d bonus points`** and granted %s!",
				res.TotalDays, res.BonusPoints, roleMention,
			)
		}

		return &discordgo.MessageEmbed{
			Title: fmt.Sprintf("✅ Submission Approved • Day %d (`%s`)", sub.DayNumber, sub.Code),
			Description: fmt.Sprintf(
				"<@%s>'s submission for **Day %d** was approved by <@%s>!\n"+
					"Awarded **`+%d points`** and marked **Day %d** complete.%s",
				sub.UserID, sub.DayNumber, sub.ReviewedByID, res.DailyPoints, sub.DayNumber, extra,
			),
			Color: 0x2ECC71,
			Fields: []*discordgo.MessageEmbedField{
				{
					Name:   "Member",
					Value:  fmt.Sprintf("<@%s>", sub.UserID),
					Inline: true,
				},
				{
					Name:   "Approved By",
					Value:  fmt.Sprintf("<@%s>", sub.ReviewedByID),
					Inline: true,
				},
				{
					Name:   "Progress",
					Value:  fmt.Sprintf("**%d / %d** days", res.CompletedDays, res.TotalDays),
					Inline: true,
				},
				{
					Name:   "💬 Discussion Thread",
					Value:  threadField,
					Inline: false,
				},
			},
			Footer: &discordgo.MessageEmbedFooter{
				Text: fmt.Sprintf("Kink Utopia • %s • Submission %s", ch.Title, shortChallengeID(sub.ID)),
			},
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
	}

	reason := strings.TrimSpace(sub.ReviewReason)
	if reason == "" {
		reason = domain.DefaultChallengeDenialReason
	}

	return &discordgo.MessageEmbed{
		Title: fmt.Sprintf("❌ Submission Denied • Day %d (`%s`)", sub.DayNumber, sub.Code),
		Description: fmt.Sprintf(
			"<@%s>'s submission for **Day %d** was not approved by <@%s>.\n\n"+
				"**Reason:** %s\n\n"+
				"*You may submit a revised entry using `%s` while this day remains open.*",
			sub.UserID, sub.DayNumber, sub.ReviewedByID, reason, sub.Code,
		),
		Color: 0xE74C3C,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Member",
				Value:  fmt.Sprintf("<@%s>", sub.UserID),
				Inline: true,
			},
			{
				Name:   "Reviewed By",
				Value:  fmt.Sprintf("<@%s>", sub.ReviewedByID),
				Inline: true,
			},
			{
				Name:   "💬 Discussion Thread",
				Value:  threadField,
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %s • Submission %s", ch.Title, shortChallengeID(sub.ID)),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildCompletionCelebrationEmbed builds the celebratory announcement when a member finishes all 30 days.
func BuildCompletionCelebrationEmbed(ch *domain.TaskingChallenge, userID string, bonusPts int) *discordgo.MessageEmbed {
	roleLine := ""
	if ch.CompletionRoleID != "" {
		roleLine = fmt.Sprintf("• 🎖️ **Role Unlocked:** <@&%s>\n", ch.CompletionRoleID)
	}
	return &discordgo.MessageEmbed{
		Title: fmt.Sprintf("🏆 %d/%d Complete — %s Champion!", ch.TotalDays, ch.TotalDays, ch.Title),
		Description: fmt.Sprintf(
			"🎉 Huge congratulations to <@%s> for completing **all %d days** of the **%s**!\n\n"+
				"%s"+
				"• ✨ **Completion Bonus:** **`+%d points`** awarded!\n\n"+
				"*Everyone give them a round of applause!* 🌙",
			userID, ch.TotalDays, ch.Title, roleLine, bonusPts,
		),
		Color: 0xF1C40F,
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %s", ch.Title),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildDenyModal builds the quick staff modal for an optional denial reason.
func BuildDenyModal(submissionID string) *discordgo.InteractionResponseData {
	return &discordgo.InteractionResponseData{
		CustomID: ChallengeDenyModalPrefix + submissionID,
		Title:    "Deny Tasking Submission",
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{
				Components: []discordgo.MessageComponent{
					discordgo.TextInput{
						CustomID:    ChallengeDenyReasonInputID,
						Label:       "Reason for Denial (Optional)",
						Style:       discordgo.TextInputParagraph,
						Placeholder: "e.g. Missing task requirement — member may resubmit",
						Required:    false,
						MaxLength:   300,
					},
				},
			},
		},
	}
}

// BuildProgressEmbed renders a member's 30-day visual completion grid.
func BuildProgressEmbed(prog *domain.ChallengeUserProgress) *discordgo.MessageEmbed {
	ch := prog.Challenge
	var grid strings.Builder
	for _, d := range prog.Days {
		icon := "🔒"
		switch {
		case prog.ApprovedDays[d.DayNumber]:
			icon = "✅"
		case prog.PendingDays[d.DayNumber]:
			icon = "🟡"
		case d.PostedAt != nil && prog.DeniedDays[d.DayNumber]:
			icon = "❌"
		case d.PostedAt != nil:
			icon = "⬜"
		}
		grid.WriteString(fmt.Sprintf("`%02d` %s ", d.DayNumber, icon))
		if d.DayNumber%5 == 0 {
			grid.WriteString("\n")
		}
	}

	statusBadge := fmt.Sprintf("**%d / %d** days completed", prog.CompletedCount, ch.TotalDays)
	if prog.Completion != nil {
		statusBadge = fmt.Sprintf("🏆 **COMPLETED ALL %d DAYS!**", ch.TotalDays)
	}

	return &discordgo.MessageEmbed{
		Title: fmt.Sprintf("⛓️ %s — Member Progress", ch.Title),
		Description: fmt.Sprintf(
			"Progress tracker for <@%s>\n%s\n\n%s\n"+
				"*Legend: ✅ Approved • 🟡 Pending Review • ❌ Denied (Resubmit) • ⬜ Open • 🔒 Not Yet Posted*",
			prog.UserID, statusBadge, strings.TrimSpace(grid.String()),
		),
		Color: 0x9B59B6,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Completed Days",
				Value:  fmt.Sprintf("`%d / %d`", prog.CompletedCount, ch.TotalDays),
				Inline: true,
			},
			{
				Name:   "Pending Review",
				Value:  fmt.Sprintf("`%d`", prog.PendingCount),
				Inline: true,
			},
			{
				Name:   "Points Earned",
				Value:  fmt.Sprintf("`%d pts`", prog.TotalPointsEarn),
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %s", ch.Title),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildLeaderboardEmbed builds the community challenge leaderboard embed.
func BuildLeaderboardEmbed(ch *domain.TaskingChallenge, entries []*domain.ChallengeLeaderboardEntry) *discordgo.MessageEmbed {
	var desc strings.Builder
	if len(entries) == 0 {
		desc.WriteString("*No approved submissions yet! Be the first to complete Day 1!*")
	} else {
		medals := []string{"🥇", "🥈", "🥉"}
		for idx, e := range entries {
			prefix := fmt.Sprintf("`#%d`", idx+1)
			if idx < len(medals) {
				prefix = medals[idx]
			}
			badge := ""
			if e.CompletedAll {
				badge = " 🏆"
			}
			desc.WriteString(fmt.Sprintf("%s <@%s> — **%d / %d** days%s\n", prefix, e.UserID, e.CompletedDays, ch.TotalDays, badge))
		}
	}

	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("🏆 %s — Leaderboard", ch.Title),
		Description: desc.String(),
		Color:       0xF1C40F,
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %d pts/day + %d completion bonus", ch.DailyPoints, ch.CompletionBonusPoints),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildPendingEmbed lists unreviewed challenge submissions with direct Discord jump links.
func BuildPendingEmbed(ch *domain.TaskingChallenge, subs []*domain.TaskingChallengeSubmission) *discordgo.MessageEmbed {
	var desc strings.Builder
	if len(subs) == 0 {
		desc.WriteString("🟢 **All caught up!** There are currently **0** pending submissions awaiting review.")
	} else {
		for _, sub := range subs {
			msgID := sub.ReviewMessageID
			if msgID == "" {
				msgID = sub.SubmissionMessageID
			}
			jumpURL := fmt.Sprintf("https://discord.com/channels/%s/%s/%s", ch.GuildID, sub.SubmissionChannelID, msgID)
			desc.WriteString(fmt.Sprintf(
				"• **Day %02d** (`%s`) — <@%s> • <t:%d:R> • [Jump to Review](%s)\n",
				sub.DayNumber, sub.Code, sub.UserID, sub.CreatedAt.Unix(), jumpURL,
			))
		}
	}

	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("🟡 Pending Staff Reviews (%d)", len(subs)),
		Description: desc.String(),
		Color:       0xF39C12,
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Kink Utopia • %s", ch.Title),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildStatusEmbed summarizes challenge configuration, schedule, photos ready, and pending reviews.
func BuildStatusEmbed(
	ch *domain.TaskingChallenge,
	days []*domain.TaskingChallengeDay,
	readyPhotos int,
	pendingCount int,
	nextScheduled *time.Time,
) *discordgo.MessageEmbed {
	postedDays := 0
	for _, d := range days {
		if d.PostedAt != nil {
			postedDays++
		}
	}

	roleVal := "*Not set*"
	if ch.CompletionRoleID != "" {
		roleVal = fmt.Sprintf("<@&%s>", ch.CompletionRoleID)
	}
	schedVal := "*Not started (run `/challenge-staff start`)*"
	if ch.PostTime != "" {
		schedVal = fmt.Sprintf("Daily at `%s` (%s)", ch.PostTime, ch.Timezone)
		if nextScheduled != nil {
			schedVal += fmt.Sprintf("\nNext post: <t:%d:F> (<t:%d:R>)", nextScheduled.Unix(), nextScheduled.Unix())
		}
	}
	catchupVal := fmt.Sprintf("🔒 Disabled (Rolling **%d-day** window)", ch.WindowDays)
	if ch.CatchupEnabled {
		catchupVal = "🔓 **ENABLED** (All previously unlocked days open)"
	}

	channelFields := []*discordgo.MessageEmbedField{
		{Name: "Daily Prompts Channel", Value: fmt.Sprintf("<#%s>", ch.PromptsChannelID), Inline: true},
		{Name: "Submissions Channel", Value: fmt.Sprintf("<#%s>", ch.SubmissionsChannelID), Inline: true},
		{Name: "Completion Role", Value: roleVal, Inline: true},
	}
	if ch.PromptsChannelID != "" && ch.PromptsChannelID == ch.SubmissionsChannelID {
		channelFields = []*discordgo.MessageEmbedField{
			{Name: "Challenge Forum", Value: fmt.Sprintf("<#%s>", ch.PromptsChannelID), Inline: true},
			{Name: "Completion Role", Value: roleVal, Inline: true},
		}
	}

	fields := append(channelFields,
		&discordgo.MessageEmbedField{Name: "Schedule", Value: schedVal, Inline: false},
		&discordgo.MessageEmbedField{Name: "Submission Window / Catch-Up", Value: catchupVal, Inline: false},
		&discordgo.MessageEmbedField{Name: "Photos Ready", Value: fmt.Sprintf("`%d / %d` (`%s`)", readyPhotos, ch.TotalDays, ch.AssetsDir), Inline: true},
		&discordgo.MessageEmbedField{Name: "Days Posted", Value: fmt.Sprintf("`%d / %d`", postedDays, ch.TotalDays), Inline: true},
		&discordgo.MessageEmbedField{Name: "Pending Reviews", Value: fmt.Sprintf("`%d`", pendingCount), Inline: true},
	)

	return &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("⛓️ %s — Staff Status", ch.Title),
		Description: fmt.Sprintf("Status: **`%s`** • Slug: `%s`", strings.ToUpper(ch.Status), ch.Slug),
		Color:       0x5865F2,
		Fields:      fields,
		Footer: &discordgo.MessageEmbedFooter{
			Text: fmt.Sprintf("Rewards: +%d pts/day • +%d pts on %d/%d completion", ch.DailyPoints, ch.CompletionBonusPoints, ch.TotalDays, ch.TotalDays),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func shortChallengeID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	if id == "" {
		return "pending"
	}
	return id
}
