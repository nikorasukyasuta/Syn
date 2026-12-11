package points

import (
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// BuildHowToEarnPointsEmbed constructs a rich, structured Discord embed explaining
// all automatic and staff-awarded ways to earn Community Points in Kink Utopia,
// including the 40-character daily check-in rule and 14-day perk maintenance window.
func BuildHowToEarnPointsEmbed() *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Author: &discordgo.MessageEmbedAuthor{
			Name: "🌙 Kink Utopia • Community Rewards",
		},
		Title: "✨ HOW TO EARN COMMUNITY POINTS",
		Description: "There are plenty of ways to build your points, unlock new server privileges, and progress towards **The Inner Circle**!\n" +
			"━━━━━━━━━━━━━━━━━━━━",
		Color: 0xE91E63,
		Fields: []*discordgo.MessageEmbedField{
			{
				Name: "💬 Automatic Daily Activity Check-In — `5 Points / Day`",
				Value: fmt.Sprintf(
					"> Send at least **1 genuine message of %d+ characters** each day (UTC) in any regular channel to automatically earn **`+5 Points`** — no command needed!\n"+
						"• *Refreshes your **%d-day activity window** to keep Level 2–4 perks active (and instantly restores paused perks if you've been away).*",
					domain.DailyCheckinMinChars,
					domain.PerkMaintenanceDays,
				),
				Inline: false,
			},
			{
				Name: "🎭 Events & Challenges",
				Value: "🎉 **Organised Server Events** — `25 pts`\n" +
					"🎭 **Community Challenges** — `20 pts`\n" +
					"📸 **Photo Challenges** — `15 pts`\n" +
					"🏆 **Challenge Winner** — `+15 bonus`",
				Inline: true,
			},
			{
				Name: "🤝 Community & Mentorship",
				Value: "🌟 **Exceptional Contribution** — `10–25 pts`\n" +
					"📚 **Educational Discussions** — `10 pts`\n" +
					"🤝 **Helping a New Member** — `10 pts`\n" +
					"*Awarded by Staff upon participation.*",
				Inline: true,
			},
			{
				Name: "📈 Community Level Milestones",
				Value: "✨ **Level 1 — The Curious:** `0 pts`\n" +
					"🎙️ **Level 2 — The Socialite:** `100 pts` *(NSFW/Galleries w/ 18+ ID, Voice, Streams)*\n" +
					"💎 **Level 3 — The Devoted:** `300 pts` *(Exclusive Challenges, Special Events, Polls)*\n" +
					"👑 **Level 4 — The Inner Circle:** `600 pts` *(Temp Lockable VCs, Tasking, High-Protocol)*",
				Inline: false,
			},
			{
				Name: "📜 Good to Know",
				Value: "• Points are earned through **genuine participation** — not spam or message farming.\n" +
					"• **Once a level is unlocked, it remains unlocked** (stay active once every **14 days** to keep Level 2–4 role perks active).\n" +
					"• NSFW & gallery channels always require **18+ Age & ID Verification**.",
				Inline: false,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Use /points me to check your balance & progress",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildPointsGuideEmbeds constructs the official Kink Utopia Community Points & Level System
// channel guide embeds matching the server's exact brand copy.
func BuildPointsGuideEmbeds(cfg domain.PointsConfig) []*discordgo.MessageEmbed {
	roleTag := func(level int, fallback string) string {
		if id := strings.TrimSpace(cfg.RoleIDForLevel(level)); id != "" {
			return fmt.Sprintf("<@&%s>", id)
		}
		return fallback
	}

	levelsDesc := "Here at **Kink Utopia**, we believe in rewarding members who actively participate, get involved and help our community grow!\n\n" +
		"As you take part in discussions, events, challenges and general community activities, you'll earn points that unlock additional areas, privileges and opportunities within the server.\n\n" +
		"The more you contribute, the further you progress!\n\n" +
		"━━━━━━━━━━━━━━━━━━━━\n\n" +
		"## ✨ COMMUNITY LEVELS\n\n" +
		fmt.Sprintf("**✨ LEVEL 1 — THE CURIOUS** (%s)\n`0 POINTS`\nWelcome to Utopia! Everyone starts here.\n\n", roleTag(1, "Level 1")) +
		fmt.Sprintf("**🎙️ LEVEL 2 — THE SOCIALITE** (%s)\n`100 POINTS`\nUnlocks:\n"+
			"• 🔞 Access to NSFW content and gallery channels (age and ID verification required).\n"+
			"• 🔊 Access to community voice channels, group conversations and voice activities.\n"+
			"• 🎲 Access to games and movie streaming.\n\n", roleTag(2, "Level 2")) +
		fmt.Sprintf("**💎 LEVEL 3 — THE DEVOTED** (%s)\n`300 POINTS`\nUnlocks:\n"+
			"• 🎭 Exclusive community challenges.\n"+
			"• 🎉 Access to special events.\n"+
			"• 📊 Member polls and additional community opportunities.\n"+
			"• 🏆 Additional opportunities to earn rewards.\n\n", roleTag(3, "Level 3")) +
		fmt.Sprintf("**👑 LEVEL 4 — THE INNER CIRCLE** (%s)\n`600 POINTS`\nUnlocks:\n"+
			"• 🔐 Ability to create and manage temporary lockable voice channels.\n"+
			"• ⛓️ Access to the Utopia Tasking section, including negotiated tasks, challenges and consensual D/s activities.\n"+
			"• 👑 High-Protocol chat", roleTag(4, "Level 4"))

	infoDesc := "❤️ Points are awarded for genuine participation, not spam or message farming.\n\n" +
		"❤️ Daily check-ins and routine activities are subject to earning limits.\n\n" +
		"❤️ Challenge and event points are awarded for actual participation, not simply signing up.\n\n" +
		"❤️ Points cannot be bought, sold, transferred or exchanged between members.\n\n" +
		"❤️ Once a level is unlocked, it remains unlocked.\n\n" +
		"❤️ To maintain your Level 2–4 role perks, stay active with at least 1 message or community activity every **14 days** (perks pause while inactive and automatically restore on your next activity).\n\n" +
		"❤️ All restricted content still requires appropriate age and ID verification, regardless of points or level.\n\n" +
		"❤️ Tasking access does not override consent, negotiation, personal limits or server rules.\n\n" +
		"❤️ Lockable voice channels remain subject to Utopia rules and moderator oversight.\n\n" +
		"❤️ Staff reserve the right to review, adjust or remove points obtained through abuse of the system.\n\n" +
		"━━━━━━━━━━━━━━━━━━━━\n\n" +
		"## 👑 YOUR JOURNEY THROUGH UTOPIA\n\n" +
		"Whether you're here to socialise, learn, participate, make friends or become part of our Inner Circle, there's always something to work towards.\n\n" +
		"**Get involved. Be respectful. Support your community. Earn your place.**\n\n" +
		"Your journey through Utopia starts now. 🌙"

	earnEmbed := BuildHowToEarnPointsEmbed()
	earnEmbed.Footer = nil
	earnEmbed.Timestamp = ""

	return []*discordgo.MessageEmbed{
		{
			Title:       "🌙 KINK UTOPIA — COMMUNITY POINTS & LEVEL SYSTEM",
			Description: levelsDesc,
			Color:       0x9B59B6,
		},
		earnEmbed,
		{
			Title:       "📜 IMPORTANT INFORMATION",
			Description: infoDesc,
			Color:       0xF1C40F,
			Footer: &discordgo.MessageEmbedFooter{
				Text: "Kink Utopia • Use the buttons below or /points to check your progress",
			},
		},
	}
}

// BuildPointsGuideComponents returns the interactive action row attached to the Community Points & Level guide post.
func BuildPointsGuideComponents() []discordgo.MessageComponent {
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: PointsMyProfileButtonID,
					Label:    "My Points & Level",
					Style:    discordgo.PrimaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🌙"},
				},
				discordgo.Button{
					CustomID: PointsHowToEarnButtonID,
					Label:    "How to Earn Points",
					Style:    discordgo.SuccessButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "✨"},
				},
				discordgo.Button{
					CustomID: PointsLeaderboardButtonID,
					Label:    "Community Leaderboard",
					Style:    discordgo.SecondaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "🏆"},
				},
			},
		},
	}
}

// BuildMemberProfileEmbed renders a member's Kink Utopia level card, progress bar, unlocked perks, and recent history.
func BuildMemberProfileEmbed(
	user *discordgo.User,
	mp *domain.MemberPoints,
	recent []*domain.PointsAuditEntry,
) *discordgo.MessageEmbed {
	if mp == nil {
		mp = &domain.MemberPoints{Points: 0, HighestLevel: domain.LevelCurious}
	}
	tier := domain.GetLevelTier(mp.HighestLevel)

	displayName := mp.UserID
	var avatarURL string
	if user != nil {
		if user.GlobalName != "" {
			displayName = user.GlobalName
		} else if user.Username != "" {
			displayName = user.Username
		}
		avatarURL = user.AvatarURL("256")
	}

	progressText := "👑 **Maximum Level Reached — You are part of The Inner Circle!**"
	if nextTier, hasNext := domain.NextLevelTier(mp.HighestLevel); hasNext {
		needed := nextTier.MinPoints - mp.Points
		if needed < 0 {
			needed = 0
		}
		bar := renderProgressBar(mp.Points, tier.MinPoints, nextTier.MinPoints, 12)
		progressText = fmt.Sprintf(
			"%s `%d / %d pts`\n**%d points** needed for **%s %s**",
			bar, mp.Points, nextTier.MinPoints, needed, nextTier.Emoji, nextTier.FullName,
		)
	}

	var unlocksBuilder strings.Builder
	for _, u := range tier.Unlocks {
		unlocksBuilder.WriteString("• " + u + "\n")
	}

	nowUTC := time.Now().UTC()
	perkStatus := "🟢 **Active** *(Level 1 base access)*"
	if mp.HighestLevel >= domain.LevelSocialite {
		if mp.IsPerkActive(nowUTC) {
			exp := mp.PerkExpiresAt()
			if !exp.IsZero() {
				perkStatus = fmt.Sprintf("🟢 **Active & Maintained** *(14-day window refreshes on activity • valid until <t:%d:R>)*", exp.Unix())
			} else {
				perkStatus = "🟢 **Active & Maintained** *(requires activity at least once every 14 days)*"
			}
		} else {
			perkStatus = fmt.Sprintf("⏸️ **Perks Paused (14+ Days Inactive)** — *Send a message of %d+ characters in the server to immediately restore your unlocked Level 2–4 roles!*", domain.DailyCheckinMinChars)
		}
	}

	fields := []*discordgo.MessageEmbedField{
		{
			Name:   "Current Level",
			Value:  fmt.Sprintf("%s **%s**", tier.Emoji, tier.FullName),
			Inline: true,
		},
		{
			Name:   "Total Points",
			Value:  fmt.Sprintf("✨ **`%d POINTS`**", mp.Points),
			Inline: true,
		},
		{
			Name:   "Perk Activity Status (14-Day Window)",
			Value:  perkStatus,
			Inline: false,
		},
		{
			Name:   "Next Milestone",
			Value:  progressText,
			Inline: false,
		},
		{
			Name:   "Unlocked Privileges",
			Value:  strings.TrimSpace(unlocksBuilder.String()),
			Inline: false,
		},
	}

	if len(recent) > 0 {
		var hist strings.Builder
		limit := len(recent)
		if limit > 5 {
			limit = 5
		}
		for i := 0; i < limit; i++ {
			e := recent[i]
			hist.WriteString(fmt.Sprintf(
				"• `%+d pts` — %s *(<t:%d:R>)*\n",
				e.PointsDelta,
				domain.FormatActivityLabel(e.ActivityKey),
				e.CreatedAt.Unix(),
			))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "Recent Activity",
			Value:  strings.TrimSpace(hist.String()),
			Inline: false,
		})
	}

	embed := &discordgo.MessageEmbed{
		Title:       fmt.Sprintf("🌙 Kink Utopia Profile • %s", displayName),
		Description: fmt.Sprintf("Member: <@%s>", mp.UserID),
		Color:       tier.Color,
		Fields:      fields,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Once a level is unlocked, it remains unlocked",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	if avatarURL != "" {
		embed.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: avatarURL}
	}
	return embed
}

// BuildLeaderboardEmbed renders the top community contributors and their unlocked levels.
func BuildLeaderboardEmbed(entries []*domain.MemberPoints) *discordgo.MessageEmbed {
	var desc strings.Builder
	desc.WriteString("Celebrating the members who actively participate, support others, and help **Kink Utopia** grow!\n\n")
	desc.WriteString("━━━━━━━━━━━━━━━━━━━━\n\n")

	if len(entries) == 0 {
		desc.WriteString("*No community points have been recorded yet. Start chatting or join an event to earn your first points!* 🌙")
	} else {
		medals := []string{"🥇", "🥈", "🥉"}
		for idx, m := range entries {
			rankBadge := fmt.Sprintf("`#%d`", idx+1)
			if idx < len(medals) {
				rankBadge = medals[idx]
			}
			tier := domain.GetLevelTier(m.HighestLevel)
			desc.WriteString(fmt.Sprintf(
				"%s <@%s> — **`%d PTS`** • %s *%s*\n",
				rankBadge, m.UserID, m.Points, tier.Emoji, tier.FullName,
			))
		}
	}

	return &discordgo.MessageEmbed{
		Title:       "🏆 KINK UTOPIA — COMMUNITY POINTS LEADERBOARD",
		Description: desc.String(),
		Color:       0xF1C40F,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Get involved. Be respectful. Support your community.",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// BuildAuditLogEmbed renders the recent points audit ledger for Server Staff.
func BuildAuditLogEmbed(entries []*domain.PointsAuditEntry, filterUser *discordgo.User) *discordgo.MessageEmbed {
	title := "📜 Kink Utopia • Community Points Audit Log"
	if filterUser != nil {
		title = fmt.Sprintf("📜 Community Points Audit Log • @%s", filterUser.Username)
	}

	var desc strings.Builder
	if len(entries) == 0 {
		desc.WriteString("*No points audit log entries found.*")
	} else {
		for _, e := range entries {
			actor := "🤖 System"
			if e.ActorID != "" && e.ActorID != "system" {
				actor = fmt.Sprintf("<@%s>", e.ActorID)
			}
			line := fmt.Sprintf(
				"• <t:%d:f> — <@%s> **`%+d pts`** (`%d pts`, Lvl %d→%d)\n  ↳ %s • By %s",
				e.CreatedAt.Unix(),
				e.UserID,
				e.PointsDelta,
				e.PointsAfter,
				e.LevelBefore,
				e.LevelAfter,
				domain.FormatActivityLabel(e.ActivityKey),
				actor,
			)
			if e.Reason != "" {
				line += fmt.Sprintf(" — *%s*", e.Reason)
			}
			desc.WriteString(line + "\n\n")
		}
	}

	return &discordgo.MessageEmbed{
		Title:       title,
		Description: strings.TrimSpace(desc.String()),
		Color:       0x9B59B6,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • Staff Points Audit Overview",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func renderProgressBar(current, minPts, maxPts, width int) string {
	if maxPts <= minPts {
		return strings.Repeat("🟪", width)
	}
	progress := float64(current-minPts) / float64(maxPts-minPts)
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	filled := int(progress * float64(width))
	if filled > width {
		filled = width
	}
	return strings.Repeat("🟪", filled) + strings.Repeat("⬛", width-filled)
}
