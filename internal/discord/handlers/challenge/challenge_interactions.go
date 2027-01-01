package challenge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/domain"
	"syn/internal/service"
)

const maxChallengeImageDownloadBytes = 20 << 20 // 20 MiB

// HandleChallengeCommand handles the public /challenge slash command (progress, leaderboard).
func (h *ChallengeHandler) HandleChallengeCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if h == nil || h.svc == nil || i == nil {
		return
	}
	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		common.RespondEphemeral(s, i, "Use `/challenge progress` or `/challenge leaderboard`.")
		return
	}

	guildID := h.resolveGuildID(i.GuildID)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	subCmd := cmdData.Options[0]
	switch subCmd.Name {
	case "progress":
		targetID := extractUserID(i)
		for _, opt := range subCmd.Options {
			if opt.Name == "member" {
				if u := common.ResolveTargetUser(s, cmdData, opt); u != nil {
					targetID = u.ID
				}
			}
		}
		prog, err := h.svc.GetUserProgress(ctx, guildID, targetID)
		if err != nil {
			if errors.Is(err, domain.ErrChallengeNotFound) {
				common.RespondEphemeral(s, i, "ℹ️ No Tasking Challenge is currently configured.")
				return
			}
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not load progress: %v", err))
			return
		}
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Embeds: []*discordgo.MessageEmbed{BuildProgressEmbed(prog)},
				Flags:  discordgo.MessageFlagsEphemeral,
			},
		})

	case "leaderboard":
		ch, entries, err := h.svc.GetLeaderboard(ctx, guildID, 15)
		if err != nil {
			if errors.Is(err, domain.ErrChallengeNotFound) {
				common.RespondEphemeral(s, i, "ℹ️ No Tasking Challenge is currently configured.")
				return
			}
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not load leaderboard: %v", err))
			return
		}
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Embeds: []*discordgo.MessageEmbed{BuildLeaderboardEmbed(ch, entries)},
			},
		})

	default:
		common.RespondEphemeral(s, i, "Unknown `/challenge` subcommand.")
	}
}

// HandleChallengeStaffCommand handles the Staff-only /challenge-staff command suite.
func (h *ChallengeHandler) HandleChallengeStaffCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if h == nil || h.svc == nil || i == nil || i.Member == nil || !h.svc.IsStaff(i.Member.Roles) {
		common.RespondEphemeral(s, i, "❌ Access Denied: `/challenge-staff` is restricted to Server Staff.")
		return
	}

	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		common.RespondEphemeral(s, i, "Please choose a `/challenge-staff` subcommand.")
		return
	}

	subCmd := cmdData.Options[0]
	switch subCmd.Name {
	case "setup":
		h.handleStaffSetup(s, i, cmdData, subCmd)
	case "start":
		h.handleStaffStart(s, i, subCmd)
	case "set-day":
		h.handleStaffSetDay(s, i, cmdData, subCmd)
	case "post-now":
		h.handleStaffPostNow(s, i, subCmd)
	case "repost":
		h.handleStaffRepost(s, i, subCmd)
	case "post-guide":
		h.handleStaffPostGuide(s, i)
	case "sync-photos":
		h.handleStaffSyncPhotos(s, i)
	case "pending":
		h.handleStaffPending(s, i)
	case "grant-day":
		h.handleStaffGrantDay(s, i, cmdData, subCmd)
	case "status":
		h.handleStaffStatus(s, i)
	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown subcommand: `%s`", subCmd.Name))
	}
}

// HandleChallengeAdminCommand handles the Administrator-only /challenge-admin command
// (enabling catch-up for earlier unlocked days, setting rolling window days, pausing/resuming).
func (h *ChallengeHandler) HandleChallengeAdminCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if h == nil || h.svc == nil || i == nil || i.Member == nil {
		return
	}

	cmdData := i.ApplicationCommandData()
	if len(cmdData.Options) == 0 {
		common.RespondEphemeral(s, i, "Use `/challenge-admin catchup`, `window`, `pause`, or `resume`.")
		return
	}

	guildID := h.resolveGuildID(i.GuildID)
	actorID := extractUserID(i)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	subCmd := cmdData.Options[0]
	switch subCmd.Name {
	case "catchup":
		enabled := false
		for _, opt := range subCmd.Options {
			if opt.Name == "enabled" {
				enabled = opt.BoolValue()
			}
		}
		ch, err := h.svc.SetCatchupEnabled(ctx, guildID, enabled, actorID)
		if err != nil {
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed updating catch-up mode: %v", err))
			return
		}
		_, _ = h.PostOrUpdateGuide(ctx, s, ch)
		if enabled {
			common.RespondEphemeral(s, i, "🔓 **Catch-Up Mode ENABLED!** Members can now submit for **any previously unlocked day** using that day's code. Updated the guide at the top of the prompts channel.")
		} else {
			common.RespondEphemeral(s, i, fmt.Sprintf("🔒 **Catch-Up Mode DISABLED.** Submissions are back to the rolling **%d-day** window. Updated the guide at the top of the prompts channel.", ch.WindowDays))
		}

	case "window":
		days := domain.DefaultChallengeWindowDays
		for _, opt := range subCmd.Options {
			if opt.Name == "days" {
				days = int(opt.IntValue())
			}
		}
		ch, err := h.svc.SetWindowDays(ctx, guildID, days, actorID)
		if err != nil {
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed updating submission window: %v", err))
			return
		}
		_, _ = h.PostOrUpdateGuide(ctx, s, ch)
		common.RespondEphemeral(s, i, fmt.Sprintf("⏰ Submission window updated to **%d day(s)** and refreshed the prompts channel guide.", ch.WindowDays))

	case "pause":
		if _, err := h.svc.SetStatus(ctx, guildID, domain.ChallengeStatusPaused, actorID); err != nil {
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed pausing challenge: %v", err))
			return
		}
		common.RespondEphemeral(s, i, "⏸️ Daily scheduled prompt posting is now **PAUSED**. Existing submissions and staff review buttons continue to work.")

	case "resume":
		if _, err := h.svc.SetStatus(ctx, guildID, domain.ChallengeStatusActive, actorID); err != nil {
			common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed resuming challenge: %v", err))
			return
		}
		common.RespondEphemeral(s, i, "▶️ Daily scheduled prompt posting is now **ACTIVE** again.")

	default:
		common.RespondEphemeral(s, i, fmt.Sprintf("Unknown `/challenge-admin` subcommand: `%s`", subCmd.Name))
	}
}

func (h *ChallengeHandler) handleStaffSetup(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	h.deferEphemeral(s, i)
	opts := common.OptionsToMap(subCmd.Options)

	guildID := h.resolveGuildID(i.GuildID)
	params := service.ChallengeSetupParams{
		GuildID:   guildID,
		ActorID:   extractUserID(i),
		TotalDays: domain.DefaultChallengeTotalDays,
	}

	var forumID string
	if opt := opts["forum_channel"]; opt != nil {
		if ch := common.ResolveTargetChannel(s, cmdData, opt); ch != nil {
			forumID = ch.ID
		} else if raw, ok := opt.Value.(string); ok {
			forumID = raw
		}
	}
	if opt := opts["prompts_channel"]; opt != nil {
		if ch := common.ResolveTargetChannel(s, cmdData, opt); ch != nil {
			params.PromptsChannelID = ch.ID
		} else if raw, ok := opt.Value.(string); ok {
			params.PromptsChannelID = raw
		}
	}
	if opt := opts["submissions_channel"]; opt != nil {
		if ch := common.ResolveTargetChannel(s, cmdData, opt); ch != nil {
			params.SubmissionsChannelID = ch.ID
		} else if raw, ok := opt.Value.(string); ok {
			params.SubmissionsChannelID = raw
		}
	}

	// Default prompts to the "january-challange" Forum channel and submissions to "Challenge Zone"
	// (discovering existing channels/threads or auto-creating them if missing).
	var createdForum bool
	var createdSubs bool
	var parentCategoryID string
	if params.PromptsChannelID == "" {
		resolvedForumID, parentCatID, wasCreated, fErr := h.EnsureChallengeForum(s, guildID, forumID)
		if fErr != nil {
			h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed preparing the `%s` Forum channel: %v", DefaultChallengeForumName, fErr))
			return
		}
		createdForum = wasCreated
		parentCategoryID = parentCatID
		params.PromptsChannelID = resolvedForumID
	} else if forumID != "" {
		h.ensureForumTags(s, forumID)
	}

	if params.SubmissionsChannelID == "" {
		resolvedSubsID, wasSubsCreated, sErr := h.EnsureSubmissionsChannel(s, guildID, parentCategoryID, params.PromptsChannelID, "")
		if sErr != nil {
			h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed preparing the `Challenge Zone` submissions channel: %v", sErr))
			return
		}
		createdSubs = wasSubsCreated
		params.SubmissionsChannelID = resolvedSubsID
	} else if h.isForumChannel(s, params.SubmissionsChannelID) {
		h.ensureForumTags(s, params.SubmissionsChannelID)
	}

	if opt := opts["completion_role"]; opt != nil {
		if raw, ok := opt.Value.(string); ok {
			params.CompletionRoleID = raw
		}
	}
	var createdRole bool
	resolvedRoleID, wasRoleCreated, rErr := h.EnsureCompletionRole(s, guildID, params.CompletionRoleID)
	if rErr != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed preparing the `%s` completion role: %v", domain.DefaultChallengeCompletionRoleName, rErr))
		return
	}
	params.CompletionRoleID = resolvedRoleID
	createdRole = wasRoleCreated

	if opt := opts["title"]; opt != nil {
		params.Title = opt.StringValue()
	}
	if opt := opts["code_prefix"]; opt != nil {
		params.CodePrefix = opt.StringValue()
	}
	if opt := opts["assets_dir"]; opt != nil {
		params.AssetsDir = opt.StringValue()
	}
	if opt := opts["total_days"]; opt != nil {
		params.TotalDays = int(opt.IntValue())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ch, days, err := h.svc.SetupChallenge(ctx, params)
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed setting up challenge: %v", err))
		return
	}

	if h.onRoleProtect != nil && ch.CompletionRoleID != "" {
		h.onRoleProtect(ch.CompletionRoleID)
	}

	guideMsgID, guideErr := h.PostOrUpdateGuide(ctx, s, ch)
	guideNote := "✅ Pinned the **How to Participate & Points Guide** at the top of the challenge channel."
	if guideErr != nil {
		guideNote = fmt.Sprintf("⚠️ Could not post the top guide automatically: %v (run `/challenge-staff post-guide` after fixing channel permissions).", guideErr)
	} else if guideMsgID != "" {
		guideNote = fmt.Sprintf("✅ Posted & pinned the **How to Participate & Points Guide** in <#%s>.", ch.PromptsChannelID)
	}

	promptsCreatedNote := ""
	if createdForum {
		promptsCreatedNote = " *(auto-created!)*"
	}
	subsCreatedNote := ""
	if createdSubs {
		subsCreatedNote = " *(auto-created!)*"
	}
	channelSummary := fmt.Sprintf(
		"• **Daily Prompts Forum:** <#%s>%s\n• **Submissions Channel (Challenge Zone):** <#%s>%s",
		ch.PromptsChannelID, promptsCreatedNote, ch.SubmissionsChannelID, subsCreatedNote,
	)
	if ch.PromptsChannelID == ch.SubmissionsChannelID {
		channelSummary = fmt.Sprintf("• **Challenge Forum:** <#%s>%s", ch.PromptsChannelID, promptsCreatedNote)
	}

	roleCreatedNote := ""
	if createdRole {
		roleCreatedNote = " *(auto-created!)*"
	}

	readyPhotos := h.svc.CountReadyPhotos(ch, days)
	partialNote := ""
	if readyPhotos < ch.TotalDays {
		partialNote = fmt.Sprintf(
			"\n📸 **Partial Photo Set Ready (`%d / %d`):** You can start the challenge right now! Add remaining photos (`03_-_...png`..`%02d_-_...png`) to `%s` or via `/challenge-staff set-day` anytime before each future day posts.",
			readyPhotos, ch.TotalDays, ch.TotalDays, ch.AssetsDir,
		)
	}

	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"🌙 **%s** configured!\n"+
			"%s\n"+
			"• **Completion Role:** <@&%s>%s\n"+
			"• **Daily Codes:** `%s` – `%s`\n"+
			"• **Server Photo Folder:** `%s` (**%d / %d** photos currently loaded)\n"+
			"• **Submission Window:** **%d days** (Catch-Up off; Admin can enable via `/challenge-admin catchup`)\n"+
			"%s\n\n"+
			"%s\n\n"+
			"Next: Run `/challenge-staff start post_time:<HH:MM> timezone:<TZ>` whenever you're ready to launch!",
		ch.Title, channelSummary, ch.CompletionRoleID, roleCreatedNote,
		domain.DefaultChallengeDayCode(ch.CodePrefix, 1),
		domain.DefaultChallengeDayCode(ch.CodePrefix, ch.TotalDays),
		ch.AssetsDir, readyPhotos, ch.TotalDays, ch.WindowDays,
		partialNote, guideNote,
	))
}

func (h *ChallengeHandler) handleStaffStart(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	h.deferEphemeral(s, i)
	opts := common.OptionsToMap(subCmd.Options)

	postTime := ""
	timezone := "UTC"
	postDay1Now := false
	if opt := opts["post_time"]; opt != nil {
		postTime = opt.StringValue()
	}
	if opt := opts["timezone"]; opt != nil {
		timezone = opt.StringValue()
	}
	if opt := opts["post_day1_now"]; opt != nil {
		postDay1Now = opt.BoolValue()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	guildID := h.resolveGuildID(i.GuildID)
	ch, firstPostLocal, err := h.svc.StartChallenge(ctx, guildID, postTime, timezone, postDay1Now, extractUserID(i))
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Could not start challenge: %v", err))
		return
	}

	// Refresh top guide so it displays the configured daily posting time & timezone
	_, _ = h.PostOrUpdateGuide(ctx, s, ch)

	extra := fmt.Sprintf("First scheduled post: <t:%d:F> (<t:%d:R>).", firstPostLocal.Unix(), firstPostLocal.Unix())
	if postDay1Now {
		if day1, dErr := h.svc.GetDayByNumber(ctx, ch.ID, 1); dErr == nil && day1 != nil && day1.PostedAt == nil {
			if _, pErr := h.PostDayPrompt(ctx, s, ch, day1); pErr != nil {
				if errors.Is(pErr, domain.ErrChallengeDayPhotoMissing) {
					extra = fmt.Sprintf(
						"📸 **Waiting on Day 1 Photo:** Schedule is active, and Day 1 was held back so it wouldn't post blank! Place `01_-_...png` in `%s` on the server (or upload via `/challenge-staff set-day day:1 image:...`) and it will auto-post within 30 seconds.",
						ch.AssetsDir,
					)
				} else {
					extra = fmt.Sprintf("⚠️ Schedule started, but posting Day 1 now failed: %v", pErr)
				}
			} else {
				day2Time, _ := h.svc.ScheduledTimeForDay(ch, 2)
				extra = fmt.Sprintf("✅ **Day 1 posted immediately** to <#%s>! Day 2 will post <t:%d:F>.", ch.PromptsChannelID, day2Time.Unix())
			}
		}
	}

	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"🚀 **%s is now ACTIVE!**\n"+
			"• **Daily Post Time:** `%s` (%s)\n"+
			"• **Prompts Channel:** <#%s>\n"+
			"• **Submissions Channel:** <#%s>\n"+
			"%s",
		ch.Title, ch.PostTime, ch.Timezone, ch.PromptsChannelID, ch.SubmissionsChannelID, extra,
	))
}

func (h *ChallengeHandler) handleStaffSetDay(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	h.deferEphemeral(s, i)
	opts := common.OptionsToMap(subCmd.Options)

	dayNum := 0
	if opt := opts["day"]; opt != nil {
		dayNum = int(opt.IntValue())
	}
	title := ""
	if opt := opts["title"]; opt != nil {
		title = opt.StringValue()
	}
	desc := ""
	if opt := opts["description"]; opt != nil {
		desc = opt.StringValue()
	}
	code := ""
	if opt := opts["code"]; opt != nil {
		code = opt.StringValue()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	guildID := h.resolveGuildID(i.GuildID)
	ch, err := h.svc.GetChallenge(ctx, guildID)
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ %v (run `/challenge-staff setup` first).", err))
		return
	}

	savedPath := ""
	imageURL := ""
	if opt := opts["image"]; opt != nil {
		if attID, ok := opt.Value.(string); ok && cmdData.Resolved != nil && cmdData.Resolved.Attachments != nil {
			if att := cmdData.Resolved.Attachments[attID]; att != nil {
				imageURL = att.URL
				if title == "" {
					if _, parsedTitle, ok := service.ParseChallengePhotoFilename(att.Filename); ok && parsedTitle != "" {
						title = parsedTitle
					}
				}
				data, dlErr := downloadAttachmentBytes(ctx, att.URL)
				if dlErr != nil {
					h.logger.Warn("failed downloading uploaded challenge photo; keeping Discord URL fallback", "error", dlErr, "day", dayNum)
				} else if p, saveErr := h.svc.SaveDayPhotoBytes(ch, dayNum, att.Filename, data); saveErr != nil {
					h.logger.Warn("failed saving uploaded challenge photo to server folder", "error", saveErr, "day", dayNum)
				} else {
					savedPath = p
				}
			}
		}
	}

	_, day, err := h.svc.SetDayConfig(ctx, guildID, dayNum, title, desc, code, savedPath, imageURL, extractUserID(i))
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed updating Day %d: %v", dayNum, err))
		return
	}

	photoInfo := "*(unchanged)*"
	if savedPath != "" {
		photoInfo = fmt.Sprintf("Saved to server folder: `%s`", savedPath)
	} else if imageURL != "" {
		photoInfo = "Linked via Discord attachment URL"
	}

	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"✅ Updated **Day %d** of **%s**\n• **Code:** `%s`\n• **Title:** %s\n• **Photo:** %s",
		day.DayNumber, ch.Title, day.Code, day.Title, photoInfo,
	))
}

func (h *ChallengeHandler) handleStaffPostNow(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	h.deferEphemeral(s, i)
	opts := common.OptionsToMap(subCmd.Options)
	repost := false
	if opt := opts["repost"]; opt != nil {
		repost = opt.BoolValue()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	guildID := h.resolveGuildID(i.GuildID)
	var (
		ch  *domain.TaskingChallenge
		day *domain.TaskingChallengeDay
		err error
	)
	if opt := opts["day"]; opt != nil {
		dayNum := int(opt.IntValue())
		ch, err = h.svc.GetChallenge(ctx, guildID)
		if err == nil {
			day, err = h.svc.GetDayByNumber(ctx, ch.ID, dayNum)
		}
	} else {
		ch, day, err = h.svc.NextUnpostedDay(ctx, guildID)
	}
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}

	var postErr error
	if repost {
		_, postErr = h.RepostDayPrompt(ctx, s, ch, day, true)
	} else {
		_, postErr = h.PostDayPrompt(ctx, s, ch, day)
	}
	if postErr != nil {
		if errors.Is(postErr, domain.ErrChallengeDayPhotoMissing) {
			h.finishDeferredEphemeral(s, i, fmt.Sprintf(
				"❌ No photo found yet for **Day %d** in `%s` (on EC2 host: `<repo>/assets/challenges/%s/`). Upload it there or run `/challenge-staff set-day day:%d image:<file>` first!",
				day.DayNumber, ch.AssetsDir, ch.Slug, day.DayNumber,
			))
			return
		}
		if errors.Is(postErr, domain.ErrChallengeDayAlreadyPosted) {
			h.finishDeferredEphemeral(s, i, fmt.Sprintf(
				"ℹ️ **Day %d** was already posted. To replace it with an updated photo, run `/challenge-staff repost day:%d`!",
				day.DayNumber, day.DayNumber,
			))
			return
		}
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Could not post Day %d: %v", day.DayNumber, postErr))
		return
	}

	if repost {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("🔄 Reposted **Day %d (`%s`)** with its photo to <#%s>!", day.DayNumber, day.Code, ch.PromptsChannelID))
		return
	}
	h.finishDeferredEphemeral(s, i, fmt.Sprintf("✅ Posted **Day %d (`%s`)** to <#%s>!", day.DayNumber, day.Code, ch.PromptsChannelID))
}

func (h *ChallengeHandler) handleStaffRepost(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	h.deferEphemeral(s, i)
	opts := common.OptionsToMap(subCmd.Options)

	dayNum := 1
	if opt := opts["day"]; opt != nil {
		dayNum = int(opt.IntValue())
	}
	deletePrev := true
	if opt := opts["delete_previous"]; opt != nil {
		deletePrev = opt.BoolValue()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	guildID := h.resolveGuildID(i.GuildID)
	ch, err := h.svc.GetChallenge(ctx, guildID)
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}
	day, err := h.svc.GetDayByNumber(ctx, ch.ID, dayNum)
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}

	if _, err := h.RepostDayPrompt(ctx, s, ch, day, deletePrev); err != nil {
		if errors.Is(err, domain.ErrChallengeDayPhotoMissing) {
			h.finishDeferredEphemeral(s, i, fmt.Sprintf(
				"❌ Still could not find a photo for **Day %d** in `%s` (on EC2 host: `<repo>/assets/challenges/%s/`). Move the photo there or run `/challenge-staff set-day day:%d image:<file>`, then re-run `/challenge-staff repost day:%d`! *(Your previous post was NOT deleted.)*",
				dayNum, ch.AssetsDir, ch.Slug, dayNum, dayNum,
			))
			return
		}
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed reposting Day %d: %v", dayNum, err))
		return
	}

	freshDay, _ := h.svc.GetDayByNumber(ctx, ch.ID, dayNum)
	title := h.svc.ResolveDayTitle(ch, freshDay)
	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"✅ Reposted **Day %d (`%s`) — %s** with its photo to <#%s>!",
		dayNum, day.Code, title, ch.PromptsChannelID,
	))
}

func (h *ChallengeHandler) handleStaffPostGuide(s *discordgo.Session, i *discordgo.InteractionCreate) {
	h.deferEphemeral(s, i)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ch, err := h.svc.GetChallenge(ctx, h.resolveGuildID(i.GuildID))
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}
	if _, err := h.PostOrUpdateGuide(ctx, s, ch); err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Failed posting guide: %v", err))
		return
	}
	h.finishDeferredEphemeral(s, i, fmt.Sprintf("✅ Posted/updated and pinned the How-to-Participate & Points Guide in <#%s>.", ch.PromptsChannelID))
}

func (h *ChallengeHandler) handleStaffSyncPhotos(s *discordgo.Session, i *discordgo.InteractionCreate) {
	h.deferEphemeral(s, i)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ch, days, newlyLinked, err := h.svc.SyncDiscoveredPhotos(ctx, h.resolveGuildID(i.GuildID))
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}
	ready := h.svc.CountReadyPhotos(ch, days)
	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"📸 Scanned `%s`: **%d / %d** day photos ready (**%d** newly linked/updated). If a due day was waiting on a photo, the scheduler will post it within 30 seconds!",
		ch.AssetsDir, ready, ch.TotalDays, newlyLinked,
	))
}

func (h *ChallengeHandler) handleStaffPending(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	ch, subs, err := h.svc.ListPendingSubmissions(ctx, h.resolveGuildID(i.GuildID), 25)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ %v", err))
		return
	}
	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{BuildPendingEmbed(ch, subs)},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

func (h *ChallengeHandler) handleStaffGrantDay(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	cmdData discordgo.ApplicationCommandInteractionData,
	subCmd *discordgo.ApplicationCommandInteractionDataOption,
) {
	h.deferEphemeral(s, i)
	opts := common.OptionsToMap(subCmd.Options)

	target := common.ResolveTargetUser(s, cmdData, opts["member"])
	if target == nil || target.Bot {
		h.finishDeferredEphemeral(s, i, "❌ Please select a valid human member.")
		return
	}
	dayNum := int(opts["day"].IntValue())
	note := ""
	if opt := opts["note"]; opt != nil {
		note = opt.StringValue()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	res, err := h.svc.ManualGrantDay(ctx, h.resolveGuildID(i.GuildID), target.ID, dayNum, extractUserID(i), i.Member.Roles, note)
	if err != nil {
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Could not credit Day %d: %v", dayNum, err))
		return
	}

	h.handleCompletionRewardsOnDiscord(ctx, s, res)
	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"✅ Credited **Day %d** for <@%s> (`+%d pts`, now **%d / %d** days).",
		dayNum, target.ID, res.DailyPoints, res.CompletedDays, res.TotalDays,
	))
}

func (h *ChallengeHandler) handleStaffStatus(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	guildID := h.resolveGuildID(i.GuildID)
	// Sync any photos dropped into the server folder since setup before reporting status
	ch, days, _, err := h.svc.SyncDiscoveredPhotos(ctx, guildID)
	if err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("ℹ️ %v (run `/challenge-staff setup` to create one).", err))
		return
	}
	_, pendingSubs, _ := h.svc.ListPendingSubmissions(ctx, guildID, 100)
	readyPhotos := h.svc.CountReadyPhotos(ch, days)

	var nextScheduled *time.Time
	for _, d := range days {
		if d.PostedAt == nil {
			if t, ok := h.svc.ScheduledTimeForDay(ch, d.DayNumber); ok {
				nextScheduled = &t
			}
			break
		}
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{BuildStatusEmbed(ch, days, readyPhotos, len(pendingSubs), nextScheduled)},
			Flags:  discordgo.MessageFlagsEphemeral,
		},
	})
}

// HandleComponentInteraction handles the Green Approve and Red Deny Staff-only buttons on submissions.
func (h *ChallengeHandler) HandleComponentInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	if h == nil || h.svc == nil || i == nil || i.Interaction == nil {
		return false
	}

	customID := i.MessageComponentData().CustomID
	switch {
	case strings.HasPrefix(customID, ChallengeApproveButtonPrefix):
		subID := strings.TrimPrefix(customID, ChallengeApproveButtonPrefix)
		h.handleApproveButton(s, i, subID)
		return true

	case strings.HasPrefix(customID, ChallengeDenyButtonPrefix):
		subID := strings.TrimPrefix(customID, ChallengeDenyButtonPrefix)
		h.handleDenyButton(s, i, subID)
		return true

	default:
		return false
	}
}

func (h *ChallengeHandler) handleApproveButton(s *discordgo.Session, i *discordgo.InteractionCreate, subID string) {
	if i.Member == nil || !h.svc.IsStaff(i.Member.Roles) {
		common.RespondEphemeral(s, i, "🚫 **Access Denied:** Only Server Staff can approve challenge submissions.")
		return
	}

	// Immediately defer ephemerally to prevent Discord 3-second timeouts while points & roles sync
	h.deferEphemeral(s, i)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := h.svc.ApproveSubmission(ctx, subID, extractUserID(i), i.Member.Roles)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrChallengeNotStaff):
			h.finishDeferredEphemeral(s, i, "🚫 **Access Denied:** Only Server Staff can approve challenge submissions.")
		case errors.Is(err, domain.ErrChallengeSubmissionAlreadyReviewed):
			h.finishDeferredEphemeral(s, i, "⚠️ This submission has already been reviewed.")
		case errors.Is(err, domain.ErrChallengeSubmissionNotFound):
			h.finishDeferredEphemeral(s, i, "❌ Could not find that submission record.")
		default:
			h.logger.Error("failed approving challenge submission", "submission_id", subID, "error", err)
			h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Approval failed: %v", err))
		}
		return
	}

	// Assign Completion Role & post celebration immediately upon 30th day approval
	h.handleCompletionRewardsOnDiscord(ctx, s, res)

	// Update review card embed and disable Approve/Deny buttons
	h.updateReviewMessage(s, i, res)

	// If this submission is a Forum Post, update its Forum Tag to Approved
	if res.Submission.ThreadID != "" && h.isForumChannel(s, res.Challenge.SubmissionsChannelID) {
		h.applyForumThreadTag(s, res.Challenge.SubmissionsChannelID, res.Submission.ThreadID, ForumTagApproved)
	}

	msg := fmt.Sprintf(
		"✅ Approved <@%s>'s **Day %d (`%s`)** submission (`+%d pts`, **%d / %d** days).",
		res.Submission.UserID, res.Submission.DayNumber, res.Submission.Code,
		res.DailyPoints, res.CompletedDays, res.TotalDays,
	)
	if res.JustCompletedAll {
		msg += fmt.Sprintf("\n🏆 They completed all **%d days**! Granted the completion role and **`+%d bonus points`**!", res.TotalDays, res.BonusPoints)
	}
	h.finishDeferredEphemeral(s, i, msg)
}

func (h *ChallengeHandler) handleDenyButton(s *discordgo.Session, i *discordgo.InteractionCreate, subID string) {
	if i.Member == nil || !h.svc.IsStaff(i.Member.Roles) {
		common.RespondEphemeral(s, i, "🚫 **Access Denied:** Only Server Staff can deny challenge submissions.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sub, err := h.svc.GetSubmission(ctx, subID)
	if err != nil {
		common.RespondEphemeral(s, i, "❌ Could not find that submission record.")
		return
	}
	if sub.Status != domain.ChallengeSubmissionPending {
		common.RespondEphemeral(s, i, fmt.Sprintf("⚠️ This submission was already **%s** by <@%s>.", sub.Status, sub.ReviewedByID))
		return
	}

	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: BuildDenyModal(subID),
	}); err != nil {
		h.logger.Error("failed opening challenge deny modal", "submission_id", subID, "error", err)
	}
}

// HandleModalSubmit processes the Staff denial reason modal submission.
func (h *ChallengeHandler) HandleModalSubmit(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	if h == nil || h.svc == nil || i == nil || i.Interaction == nil {
		return false
	}
	data := i.ModalSubmitData()
	if !strings.HasPrefix(data.CustomID, ChallengeDenyModalPrefix) {
		return false
	}

	if i.Member == nil || !h.svc.IsStaff(i.Member.Roles) {
		common.RespondEphemeral(s, i, "🚫 **Access Denied:** Only Server Staff can deny challenge submissions.")
		return true
	}

	h.deferEphemeral(s, i)
	subID := strings.TrimPrefix(data.CustomID, ChallengeDenyModalPrefix)
	inputs := common.ExtractModalInputs(data.Components)
	reason := strings.TrimSpace(inputs[ChallengeDenyReasonInputID])

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	res, err := h.svc.DenySubmission(ctx, subID, extractUserID(i), i.Member.Roles, reason)
	if err != nil {
		if errors.Is(err, domain.ErrChallengeSubmissionAlreadyReviewed) {
			h.finishDeferredEphemeral(s, i, "⚠️ This submission has already been reviewed.")
			return true
		}
		h.logger.Error("failed denying challenge submission", "submission_id", subID, "error", err)
		h.finishDeferredEphemeral(s, i, fmt.Sprintf("❌ Denial failed: %v", err))
		return true
	}

	h.updateReviewMessage(s, i, res)

	// If this submission is a Forum Post, update its Forum Tag to Needs Revision
	if res.Submission.ThreadID != "" && h.isForumChannel(s, res.Challenge.SubmissionsChannelID) {
		h.applyForumThreadTag(s, res.Challenge.SubmissionsChannelID, res.Submission.ThreadID, ForumTagNeedsRevision)
	}

	// Notify the member in their discussion thread if one exists so they know they can resubmit
	if res.Submission.ThreadID != "" {
		_, _ = s.ChannelMessageSend(res.Submission.ThreadID, fmt.Sprintf(
			"❌ <@%s> Your **Day %d (`%s`)** submission was not approved.\n**Reason:** %s\n*You're welcome to resubmit in <#%s> starting with `%s`!*",
			res.Submission.UserID, res.Submission.DayNumber, res.Submission.Code,
			res.Submission.ReviewReason, res.Challenge.SubmissionsChannelID, res.Submission.Code,
		))
	}

	h.finishDeferredEphemeral(s, i, fmt.Sprintf(
		"❌ Denied <@%s>'s **Day %d (`%s`)** submission.\n**Reason:** %s",
		res.Submission.UserID, res.Submission.DayNumber, res.Submission.Code, res.Submission.ReviewReason,
	))
	return true
}

func (h *ChallengeHandler) handleCompletionRewardsOnDiscord(ctx context.Context, s *discordgo.Session, res *domain.ChallengeReviewResult) {
	if s == nil || res == nil || !res.JustCompletedAll {
		return
	}
	ch := res.Challenge
	userID := res.Submission.UserID

	if ch.CompletionRoleID != "" {
		if err := s.GuildMemberRoleAdd(ch.GuildID, userID, ch.CompletionRoleID); err != nil {
			h.logger.Error("failed to assign tasking challenge completion role",
				"guild_id", ch.GuildID,
				"user_id", userID,
				"role_id", ch.CompletionRoleID,
				"error", err,
			)
		} else {
			_ = h.svc.MarkCompletionRoleGranted(ctx, ch.ID, userID)
		}
	}

	// Post celebratory announcement safely: inside the Forum Post thread when in Forum mode
	// (Discord does not permit raw messages directly in a Forum channel), or in the text submissions channel.
	celebrationChannelID := ch.SubmissionsChannelID
	if h.isForumChannel(s, ch.SubmissionsChannelID) {
		if res.Submission.ThreadID != "" {
			celebrationChannelID = res.Submission.ThreadID
		} else {
			celebrationChannelID = ""
		}
	}
	if celebrationChannelID != "" {
		_, _ = s.ChannelMessageSendComplex(celebrationChannelID, &discordgo.MessageSend{
			Content:         fmt.Sprintf("🏆🎉 <@%s> has completed all **%d days** of the **%s**!", userID, ch.TotalDays, ch.Title),
			Embeds:          []*discordgo.MessageEmbed{BuildCompletionCelebrationEmbed(ch, userID, res.BonusPoints)},
			AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{userID}},
		})
	} else if h.isForumChannel(s, ch.SubmissionsChannelID) {
		// Manual /grant-day completion on a Forum challenge: create a celebratory Forum Post
		_, _ = s.ForumThreadStartComplex(ch.SubmissionsChannelID, &discordgo.ThreadStart{
			Name:                fmt.Sprintf("🏆 %d/%d Challenge Complete!", ch.TotalDays, ch.TotalDays),
			AutoArchiveDuration: 10080,
		}, &discordgo.MessageSend{
			Content:         fmt.Sprintf("🏆🎉 <@%s> has completed all **%d days** of the **%s**!", userID, ch.TotalDays, ch.Title),
			Embeds:          []*discordgo.MessageEmbed{BuildCompletionCelebrationEmbed(ch, userID, res.BonusPoints)},
			AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{userID}},
		})
	}
}

func (h *ChallengeHandler) updateReviewMessage(s *discordgo.Session, i *discordgo.InteractionCreate, res *domain.ChallengeReviewResult) {
	if s == nil || res == nil || res.Submission == nil {
		return
	}
	channelID := res.Submission.SubmissionChannelID
	msgID := res.Submission.ReviewMessageID
	if msgID == "" && i != nil && i.Message != nil {
		msgID = i.Message.ID
	}
	if channelID == "" && i != nil {
		channelID = i.ChannelID
	}
	if channelID == "" || msgID == "" {
		return
	}

	embeds := []*discordgo.MessageEmbed{BuildSubmissionReviewedEmbed(res)}
	comps := BuildSubmissionReviewComponents(res.Submission.ID, true)
	if _, err := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
		Channel:    channelID,
		ID:         msgID,
		Embeds:     &embeds,
		Components: &comps,
	}); err != nil {
		h.logger.Warn("failed updating challenge review card message", "channel_id", channelID, "message_id", msgID, "error", err)
	}
}

func (h *ChallengeHandler) deferEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate) {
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

func (h *ChallengeHandler) finishDeferredEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, message string) {
	if s == nil || i == nil || i.Interaction == nil {
		return
	}
	msg := message
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &msg}); err != nil {
		_, _ = s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Content: message,
			Flags:   discordgo.MessageFlagsEphemeral,
		})
	}
}

func (h *ChallengeHandler) resolveGuildID(interactionGuildID string) string {
	if strings.TrimSpace(interactionGuildID) != "" {
		return interactionGuildID
	}
	if h.cfg != nil {
		return h.cfg.GuildID
	}
	return ""
}

func extractUserID(i *discordgo.InteractionCreate) string {
	if i == nil {
		return ""
	}
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID
	}
	if i.User != nil {
		return i.User.ID
	}
	return ""
}

func downloadAttachmentBytes(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected HTTP %d downloading attachment", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxChallengeImageDownloadBytes))
}
