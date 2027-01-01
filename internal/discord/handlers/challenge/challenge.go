package challenge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/domain"
	"syn/internal/service"
)

type forumThreadInfo struct {
	ParentID string
	Name     string
}

// ChallengeHandler coordinates the Monthly Tasking Challenge slash commands,
// scheduled daily photo prompt posting (in a Discord Forum channel or text channel),
// submission detection, discussion threads, and indefinite Staff Approve/Deny review buttons.
type ChallengeHandler struct {
	svc               *service.ChallengeService
	cfg               *config.Config
	cache             *cache.ResourceCache
	logger            *slog.Logger
	onRoleProtect     func(roleID string)
	postMu            sync.Mutex
	forumMu           sync.RWMutex
	forumChannelCache map[string]bool
	forumTags         map[string]map[string]string
	forumThreads      map[string]forumThreadInfo
	missingPhotoLogAt map[string]time.Time
}

// NewChallengeHandler constructs a new ChallengeHandler.
func NewChallengeHandler(
	svc *service.ChallengeService,
	cfg *config.Config,
	resCache *cache.ResourceCache,
	logger *slog.Logger,
) *ChallengeHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &ChallengeHandler{
		svc:               svc,
		cfg:               cfg,
		cache:             resCache,
		logger:            logger,
		forumChannelCache: make(map[string]bool),
		forumTags:         make(map[string]map[string]string),
		forumThreads:      make(map[string]forumThreadInfo),
		missingPhotoLogAt: make(map[string]time.Time),
	}
}

// HandleThreadCreate tracks newly created Forum Posts inside the challenge Forum channel
// so starter messages arriving immediately after thread creation resolve without extra REST calls.
func (h *ChallengeHandler) HandleThreadCreate(_ *discordgo.Session, t *discordgo.ThreadCreate) {
	if h == nil || t == nil || t.Channel == nil || t.ParentID == "" {
		return
	}
	h.recordForumThread(t.ID, t.ParentID, t.Name)
}

// SetOnRoleProtect registers a callback (e.g. rrSvc.AddProtectedRoles) invoked whenever a
// completion role is configured so it cannot be self-assigned via reaction role panels.
func (h *ChallengeHandler) SetOnRoleProtect(fn func(roleID string)) {
	h.onRoleProtect = fn
}

// StartScheduler launches a background loop that checks every 30 seconds whether the next
// unposted challenge day is due in the configured timezone and posts it once.
func (h *ChallengeHandler) StartScheduler(ctx context.Context, s *discordgo.Session, guildID string) {
	if h == nil || h.svc == nil || s == nil || strings.TrimSpace(guildID) == "" {
		return
	}

	// Run an immediate check on startup in case the bot restarted right around post time
	h.CheckDueDayOnce(ctx, s, guildID)

	ticker := time.NewTicker(30 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.CheckDueDayOnce(ctx, s, guildID)
			}
		}
	}()
}

// CheckDueDayOnce evaluates whether the next unposted day is due and posts it if its photo is ready.
func (h *ChallengeHandler) CheckDueDayOnce(parentCtx context.Context, s *discordgo.Session, guildID string) {
	ctx, cancel := context.WithTimeout(parentCtx, 25*time.Second)
	defer cancel()

	ch, day, err := h.svc.NextDueDay(ctx, guildID)
	if err != nil {
		h.logger.Warn("failed checking due tasking challenge day", "guild_id", guildID, "error", err)
		return
	}
	if ch == nil || day == nil {
		return
	}

	// Allow running the challenge when only a subset of the 30 photos exist so far
	// (e.g. starting with Days 1 & 2 and adding Days 3..30 later). If the due day's photo
	// has not been added yet, wait gracefully instead of posting a blank photo-less prompt;
	// as soon as the photo is added to the server folder or via /challenge-staff set-day,
	// the next 30s scheduler check will post it automatically.
	localPath, imageURL := h.svc.ResolveDayImage(ch, day)
	if localPath == "" && imageURL == "" {
		logKey := fmt.Sprintf("%s:%d", ch.ID, day.DayNumber)
		h.forumMu.Lock()
		lastLogged := h.missingPhotoLogAt[logKey]
		shouldLog := time.Since(lastLogged) >= time.Hour
		if shouldLog {
			h.missingPhotoLogAt[logKey] = time.Now()
		}
		h.forumMu.Unlock()
		if shouldLog {
			h.logger.Warn("due challenge day is waiting for its photo to be added; will auto-post as soon as photo is present",
				"guild_id", guildID,
				"challenge_id", ch.ID,
				"day", day.DayNumber,
				"assets_dir", ch.AssetsDir,
			)
		}
		return
	}

	if _, err := h.PostDayPrompt(ctx, s, ch, day); err != nil && !errors.Is(err, domain.ErrChallengeDayAlreadyPosted) {
		h.logger.Error("failed posting scheduled challenge day prompt",
			"guild_id", guildID,
			"challenge_id", ch.ID,
			"day", day.DayNumber,
			"error", err,
		)
	}
}

// PostDayPrompt posts a single day's task photo, embed, and simple daily code to the Daily Prompts channel
// and atomically marks the day as posted so it can never be double-posted.
func (h *ChallengeHandler) PostDayPrompt(
	ctx context.Context,
	s *discordgo.Session,
	ch *domain.TaskingChallenge,
	day *domain.TaskingChallengeDay,
) (string, error) {
	return h.postDayPromptInternal(ctx, s, ch, day, false, false)
}

// RepostDayPrompt re-scans disk for newly added photos, verifies the day's photo is present,
// optionally deletes the previous prompt post/thread, and publishes a fresh Day prompt with its photo.
func (h *ChallengeHandler) RepostDayPrompt(
	ctx context.Context,
	s *discordgo.Session,
	ch *domain.TaskingChallenge,
	day *domain.TaskingChallengeDay,
	deletePrevious bool,
) (string, error) {
	return h.postDayPromptInternal(ctx, s, ch, day, true, deletePrevious)
}

func (h *ChallengeHandler) postDayPromptInternal(
	ctx context.Context,
	s *discordgo.Session,
	ch *domain.TaskingChallenge,
	day *domain.TaskingChallengeDay,
	forceRepost bool,
	deletePrevious bool,
) (string, error) {
	if s == nil || ch == nil || day == nil {
		return "", domain.ErrChallengeDayNotFound
	}

	h.postMu.Lock()
	defer h.postMu.Unlock()

	// Sync any newly added disk photos first so titles/paths are fresh
	if syncedCh, _, _, syncErr := h.svc.SyncDiscoveredPhotos(ctx, ch.GuildID); syncErr == nil && syncedCh != nil {
		ch = syncedCh
	}

	// Re-check latest DB row under lock before posting
	fresh, err := h.svc.GetDayByNumber(ctx, ch.ID, day.DayNumber)
	if err == nil && fresh != nil {
		day = fresh
	}
	if !forceRepost && day.PostedAt != nil {
		return day.PromptMessageID, domain.ErrChallengeDayAlreadyPosted
	}

	now := time.Now().UTC()
	localPath, imageURL := h.svc.ResolveDayImage(ch, day)
	if localPath == "" && imageURL == "" {
		return "", domain.ErrChallengeDayPhotoMissing
	}

	var rawBytes []byte
	if localPath != "" {
		var readErr error
		rawBytes, readErr = os.ReadFile(localPath)
		if readErr != nil {
			h.logger.Warn("failed reading local challenge day image",
				"path", localPath, "day", day.DayNumber, "error", readErr)
			if imageURL == "" {
				return "", fmt.Errorf("%w: could not read %s: %v", domain.ErrChallengeDayPhotoMissing, localPath, readErr)
			}
		}
	}

	// Only delete the previous post AFTER confirming we have a readable photo ready to replace it!
	if forceRepost && deletePrevious && day.PromptMessageID != "" {
		if h.isForumChannel(s, ch.PromptsChannelID) {
			if _, delErr := s.ChannelDelete(day.PromptMessageID); delErr != nil {
				h.logger.Warn("could not delete previous day forum post before repost",
					"thread_id", day.PromptMessageID, "day", day.DayNumber, "error", delErr)
			}
		} else {
			if delErr := s.ChannelMessageDelete(ch.PromptsChannelID, day.PromptMessageID); delErr != nil {
				h.logger.Warn("could not delete previous day prompt message before repost",
					"channel_id", ch.PromptsChannelID, "message_id", day.PromptMessageID, "error", delErr)
			}
		}
	}

	// Automatically pick up a human-readable title from filenames like "01_-_Behind_the_Identity.png"
	dayCopy := *day
	dayCopy.Title = h.svc.ResolveDayTitle(ch, day)
	day = &dayCopy

	submissionsIsForum := h.isForumChannel(s, ch.SubmissionsChannelID)
	var msgSend *discordgo.MessageSend
	if len(rawBytes) > 0 {
		filename := filepath.Base(localPath)
		embed := BuildDailyPromptEmbed(ch, day, filename, "", now, submissionsIsForum)
		msgSend = &discordgo.MessageSend{
			Content: fmt.Sprintf("🔔 **%s — Day %d** is now live! Daily Code: **`%s`**", ch.Title, day.DayNumber, day.Code),
			Embeds:  []*discordgo.MessageEmbed{embed},
			Files: []*discordgo.File{
				{
					Name:   filename,
					Reader: bytes.NewReader(rawBytes),
				},
			},
		}
	}

	if msgSend == nil {
		embed := BuildDailyPromptEmbed(ch, day, "", imageURL, now, submissionsIsForum)
		msgSend = &discordgo.MessageSend{
			Content: fmt.Sprintf("🔔 **%s — Day %d** is now live! Daily Code: **`%s`**", ch.Title, day.DayNumber, day.Code),
			Embeds:  []*discordgo.MessageEmbed{embed},
		}
	}

	var msgID string
	if h.isForumChannel(s, ch.PromptsChannelID) {
		postTitle := fmt.Sprintf("⛓️ Day %02d (%s) — %s", day.DayNumber, day.Code, day.Title)
		if strings.TrimSpace(day.Title) == "" {
			postTitle = fmt.Sprintf("⛓️ Day %02d (%s) Task", day.DayNumber, day.Code)
		}
		if runes := []rune(postTitle); len(runes) > 95 {
			postTitle = string(runes[:95])
		}
		var appliedTags []string
		if tagID := h.lookupForumTagID(s, ch.PromptsChannelID, ForumTagDailyPrompt); tagID != "" {
			appliedTags = []string{tagID}
		}
		createdThread, tErr := s.ForumThreadStartComplex(ch.PromptsChannelID, &discordgo.ThreadStart{
			Name:                postTitle,
			AutoArchiveDuration: 10080, // 7 days
			AppliedTags:         appliedTags,
		}, msgSend)
		if tErr != nil {
			return "", fmt.Errorf("creating daily prompt forum post in %s: %w", ch.PromptsChannelID, tErr)
		}
		if createdThread != nil {
			msgID = createdThread.ID
			h.recordForumThread(createdThread.ID, ch.PromptsChannelID, postTitle)
		}
	} else {
		postedMsg, sendErr := s.ChannelMessageSendComplex(ch.PromptsChannelID, msgSend)
		if sendErr != nil {
			return "", fmt.Errorf("sending daily prompt to channel %s: %w", ch.PromptsChannelID, sendErr)
		}
		if postedMsg != nil {
			msgID = postedMsg.ID
		}
	}

	if forceRepost {
		if err := h.svc.ForceMarkDayPosted(ctx, ch.ID, day.DayNumber, msgID); err != nil {
			return msgID, err
		}
	} else {
		if err := h.svc.MarkDayPosted(ctx, ch.ID, day.DayNumber, msgID); err != nil {
			return msgID, err
		}
	}

	h.logger.Info("posted daily tasking challenge prompt",
		"guild_id", ch.GuildID,
		"challenge_id", ch.ID,
		"day", day.DayNumber,
		"code", day.Code,
		"channel_id", ch.PromptsChannelID,
		"message_id", msgID,
	)
	return msgID, nil
}

// PostOrUpdateGuide posts (and pins) or updates in-place the How-to-Participate & Points Guide
// at the top of the Daily Prompts channel.
func (h *ChallengeHandler) PostOrUpdateGuide(ctx context.Context, s *discordgo.Session, ch *domain.TaskingChallenge) (string, error) {
	if s == nil || ch == nil || ch.PromptsChannelID == "" {
		return "", domain.ErrChallengeNotFound
	}

	pointsRef := ""
	if h.cfg != nil && h.cfg.PointsChannelID != "" {
		pointsRef = fmt.Sprintf("<#%s>", h.cfg.PointsChannelID)
	} else if h.cache != nil {
		if id, ok := h.cache.GetChannelID(domain.DefaultPointsChannelName); ok && id != "" {
			pointsRef = fmt.Sprintf("<#%s>", id)
		}
	}

	submissionsIsForum := h.isForumChannel(s, ch.SubmissionsChannelID)
	embed := BuildChallengeGuideEmbed(ch, pointsRef, submissionsIsForum)

	if h.isForumChannel(s, ch.PromptsChannelID) {
		// In a Discord Forum channel, the guide is a pinned Forum Post (whose starter message ID == thread ID).
		if ch.GuideMessageID != "" {
			embeds := []*discordgo.MessageEmbed{embed}
			if _, err := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
				Channel: ch.GuideMessageID,
				ID:      ch.GuideMessageID,
				Embeds:  &embeds,
			}); err == nil {
				return ch.GuideMessageID, nil
			}
		}

		var appliedTags []string
		if tagID := h.lookupForumTagID(s, ch.PromptsChannelID, ForumTagGuide); tagID != "" {
			appliedTags = []string{tagID}
		}
		guideTitle := fmt.Sprintf("📌 %s — How to Participate & Points Guide", ch.Title)
		if runes := []rune(guideTitle); len(runes) > 95 {
			guideTitle = string(runes[:95])
		}
		thread, err := s.ForumThreadStartComplex(ch.PromptsChannelID, &discordgo.ThreadStart{
			Name:                guideTitle,
			AutoArchiveDuration: 10080, // 7 days
			AppliedTags:         appliedTags,
		}, &discordgo.MessageSend{
			Embeds: []*discordgo.MessageEmbed{embed},
		})
		if err != nil {
			return "", fmt.Errorf("creating pinned guide forum post: %w", err)
		}
		if thread != nil && thread.ID != "" {
			// Pin the Forum Post to the very top of the Forum channel
			pinned := discordgo.ChannelFlagPinned
			_, _ = s.ChannelEditComplex(thread.ID, &discordgo.ChannelEdit{Flags: &pinned})
			h.recordForumThread(thread.ID, ch.PromptsChannelID, guideTitle)
			_ = h.svc.SetGuideMessageID(ctx, ch.ID, thread.ID)
			ch.GuideMessageID = thread.ID
			return thread.ID, nil
		}
		return "", nil
	}

	if ch.GuideMessageID != "" {
		embeds := []*discordgo.MessageEmbed{embed}
		if _, err := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			Channel: ch.PromptsChannelID,
			ID:      ch.GuideMessageID,
			Embeds:  &embeds,
		}); err == nil {
			return ch.GuideMessageID, nil
		}
	}

	msg, err := s.ChannelMessageSendEmbed(ch.PromptsChannelID, embed)
	if err != nil {
		return "", fmt.Errorf("posting challenge guide embed: %w", err)
	}
	if msg != nil && msg.ID != "" {
		_ = s.ChannelMessagePin(ch.PromptsChannelID, msg.ID)
		_ = h.svc.SetGuideMessageID(ctx, ch.ID, msg.ID)
		ch.GuideMessageID = msg.ID
		return msg.ID, nil
	}
	return "", nil
}

// HandleMessageCreate listens for challenge submissions both in a Discord Forum channel
// (where each member submission is a Forum Post with a built-in discussion thread) and in
// a standard Text submissions channel (creating a discussion thread on the submission message).
func (h *ChallengeHandler) HandleMessageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	if h == nil || h.svc == nil || s == nil || m == nil || m.Author == nil || m.Author.Bot {
		return
	}
	if m.GuildID == "" {
		return
	}

	// Resolve whether this message is inside a Forum Post thread or directly in a text channel.
	var (
		lookupChannelID = m.ChannelID
		inForumPost     bool
		forumThreadName string
	)

	cachedSubCh := h.svc.CachedSubmissionsChannelID(m.GuildID)
	if cachedSubCh != "" && cachedSubCh != m.ChannelID {
		// Check if m.ChannelID is a Forum Post thread belonging to cachedSubCh
		if info, ok := h.getForumThread(m.ChannelID); ok {
			if info.ParentID != cachedSubCh {
				return
			}
			inForumPost = true
			lookupChannelID = info.ParentID
			forumThreadName = info.Name
		} else if s.State != nil {
			if chObj, err := s.State.Channel(m.ChannelID); err == nil && chObj != nil {
				if !chObj.IsThread() || chObj.ParentID != cachedSubCh {
					return
				}
				inForumPost = true
				lookupChannelID = chObj.ParentID
				forumThreadName = chObj.Name
				h.recordForumThread(chObj.ID, chObj.ParentID, chObj.Name)
			} else if m.ID == m.ChannelID {
				// Starter message of a brand-new Forum Post before State cache updated
				if fetched, fErr := s.Channel(m.ChannelID); fErr == nil && fetched != nil && fetched.IsThread() && fetched.ParentID == cachedSubCh {
					inForumPost = true
					lookupChannelID = fetched.ParentID
					forumThreadName = fetched.Name
					h.recordForumThread(fetched.ID, fetched.ParentID, fetched.Name)
				} else {
					return
				}
			} else {
				return
			}
		} else if m.ID == m.ChannelID {
			if fetched, fErr := s.Channel(m.ChannelID); fErr == nil && fetched != nil && fetched.IsThread() && fetched.ParentID == cachedSubCh {
				inForumPost = true
				lookupChannelID = fetched.ParentID
				forumThreadName = fetched.Name
				h.recordForumThread(fetched.ID, fetched.ParentID, fetched.Name)
			} else {
				return
			}
		} else {
			return
		}
	}

	if strings.TrimSpace(m.Content) == "" && strings.TrimSpace(forumThreadName) == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	// Match leading code in message body first; for Forum Post starter messages, also check the Forum Post title!
	ch, day, err := h.svc.MatchSubmission(ctx, m.GuildID, lookupChannelID, m.Content)
	if err != nil {
		h.logger.Warn("error matching challenge submission code", "guild_id", m.GuildID, "channel_id", m.ChannelID, "error", err)
		return
	}
	if (ch == nil || day == nil) && inForumPost && forumThreadName != "" {
		ch, day, err = h.svc.MatchSubmission(ctx, m.GuildID, lookupChannelID, forumThreadName)
		if err != nil {
			h.logger.Warn("error matching challenge submission code from forum title", "guild_id", m.GuildID, "channel_id", m.ChannelID, "error", err)
			return
		}
	}
	if ch == nil || day == nil {
		return
	}

	// Never treat replies inside the pinned Guide post or a Daily Prompt post as new submissions
	if inForumPost {
		if m.ChannelID == ch.GuideMessageID {
			return
		}
		if day.PromptMessageID != "" && m.ChannelID == day.PromptMessageID {
			return
		}
	}

	submissionSnippet := strings.TrimSpace(m.Content)
	if submissionSnippet == "" {
		submissionSnippet = forumThreadName
	}

	sub, err := h.svc.CreateSubmission(ctx, ch, day, m.Author.ID, m.ChannelID, m.ID, submissionSnippet)
	if err != nil {
		h.replySubmissionError(s, m, ch, day, err)
		return
	}

	// 1. Resolve discussion thread:
	//    - In a Forum channel, the Forum Post itself IS the discussion thread.
	//    - If SubmissionsChannelID is already a Thread/Forum Post (e.g. "Challenge Zone" thread), Discord
	//      forbids sub-threads so the thread itself serves as the discussion channel.
	//    - In a standard Text channel (e.g. "#challenge-zone"), create a public discussion thread on the message.
	threadID := ""
	if inForumPost {
		threadID = m.ChannelID
		h.applyForumThreadTag(s, ch.SubmissionsChannelID, threadID, ForumTagPendingReview)
	} else if h.isThreadChannel(s, m.ChannelID) {
		threadID = m.ChannelID
	} else {
		threadName := fmt.Sprintf("Day %02d (%s) • %s", day.DayNumber, day.Code, m.Author.Username)
		if runes := []rune(threadName); len(runes) > 95 {
			threadName = string(runes[:95])
		}
		if thread, tErr := s.MessageThreadStartComplex(m.ChannelID, m.ID, &discordgo.ThreadStart{
			Name:                threadName,
			AutoArchiveDuration: 1440, // 24 hours
		}); tErr != nil {
			h.logger.Warn("failed to create discussion thread for challenge submission",
				"channel_id", m.ChannelID,
				"message_id", m.ID,
				"submission_id", sub.ID,
				"error", tErr,
			)
		} else if thread != nil {
			threadID = thread.ID
			_, _ = s.ChannelMessageSend(threadID, fmt.Sprintf(
				"💬 Discussion thread for <@%s>'s **Day %d (`%s`)** submission! Feel free to cheer them on or discuss the task here.",
				m.Author.ID, day.DayNumber, day.Code,
			))
		}
	}

	// 2. Immediately post the Staff Review Card right after the submission (inside the Forum Post or text channel)
	reviewMsg, rErr := s.ChannelMessageSendComplex(m.ChannelID, &discordgo.MessageSend{
		Content:    fmt.Sprintf("📬 <@%s> — your **Day %d (`%s`)** submission has been received for Staff review!", m.Author.ID, day.DayNumber, day.Code),
		Embeds:     []*discordgo.MessageEmbed{BuildSubmissionAcceptedEmbed(ch, sub, threadID)},
		Components: BuildSubmissionReviewComponents(sub.ID, false),
		Reference: &discordgo.MessageReference{
			MessageID: m.ID,
			ChannelID: m.ChannelID,
			GuildID:   m.GuildID,
		},
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{m.Author.ID}},
	})
	if rErr != nil {
		h.logger.Error("failed to post challenge submission review card",
			"channel_id", m.ChannelID,
			"submission_id", sub.ID,
			"error", rErr,
		)
		return
	}

	reviewMsgID := ""
	if reviewMsg != nil {
		reviewMsgID = reviewMsg.ID
	}
	if err := h.svc.UpdateSubmissionThreadAndReview(ctx, sub.ID, threadID, reviewMsgID); err != nil {
		h.logger.Warn("failed to store challenge thread/review IDs", "submission_id", sub.ID, "error", err)
	}

	h.logger.Info("accepted tasking challenge submission for staff review",
		"submission_id", sub.ID,
		"user_id", m.Author.ID,
		"day", day.DayNumber,
		"code", day.Code,
		"in_forum_post", inForumPost,
		"thread_id", threadID,
		"review_message_id", reviewMsgID,
	)
}

func (h *ChallengeHandler) replySubmissionError(
	s *discordgo.Session,
	m *discordgo.MessageCreate,
	ch *domain.TaskingChallenge,
	day *domain.TaskingChallengeDay,
	err error,
) {
	var msg string
	switch {
	case errors.Is(err, domain.ErrChallengeDayNotPosted):
		msg = fmt.Sprintf("🔒 <@%s> **Day %d (`%s`)** has not been posted yet! Wait until it unlocks in <#%s>.", m.Author.ID, day.DayNumber, day.Code, ch.PromptsChannelID)
	case errors.Is(err, domain.ErrChallengeSubmissionWindowClosed):
		msg = fmt.Sprintf(
			"⏰ <@%s> The **%d-day submission window** for **Day %d (`%s`)** has closed. *(Admins may enable Catch-Up Mode later in the challenge to reopen previous unlocked days.)*",
			m.Author.ID, ch.WindowDays, day.DayNumber, day.Code,
		)
	case errors.Is(err, domain.ErrChallengeAlreadySubmitted):
		msg = fmt.Sprintf("ℹ️ <@%s> You already have a pending or approved submission for **Day %d (`%s`)** — check `/challenge progress`.", m.Author.ID, day.DayNumber, day.Code)
	default:
		h.logger.Error("failed creating challenge submission", "error", err, "user_id", m.Author.ID, "day", day.DayNumber)
		msg = fmt.Sprintf("❌ <@%s> Could not record your submission right now. Please try again or contact Staff.", m.Author.ID)
	}

	_, _ = s.ChannelMessageSendComplex(m.ChannelID, &discordgo.MessageSend{
		Content: msg,
		Reference: &discordgo.MessageReference{
			MessageID: m.ID,
			ChannelID: m.ChannelID,
			GuildID:   m.GuildID,
		},
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{m.Author.ID}},
	})
}
