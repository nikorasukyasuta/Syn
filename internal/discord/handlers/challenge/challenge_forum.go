package challenge

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/bwmarrin/discordgo"
)

const (
	// DefaultChallengeForumName is the Discord Forum channel name for the January Tasking Challenge.
	// Discord normalizes forum channel names to lowercase hyphen-separated format.
	DefaultChallengeForumName = "january-challange"

	ForumTagGuide         = "Guide"
	ForumTagDailyPrompt   = "Daily Prompt"
	ForumTagPendingReview = "Pending Review"
	ForumTagApproved      = "Approved"
	ForumTagNeedsRevision = "Needs Revision"
)

var defaultForumTags = []discordgo.ForumTag{
	{Name: ForumTagGuide, Moderated: true, EmojiName: "📌"},
	{Name: ForumTagDailyPrompt, Moderated: true, EmojiName: "⛓️"},
	{Name: ForumTagPendingReview, Moderated: true, EmojiName: "🟡"},
	{Name: ForumTagApproved, Moderated: true, EmojiName: "✅"},
	{Name: ForumTagNeedsRevision, Moderated: true, EmojiName: "❌"},
}

// EnsureChallengeForum resolves the requested Forum channel, discovers an existing
// "january-challange" / "january-challenge" Forum channel, or creates "january-challange"
// automatically and ensures status tags exist on it.
func (h *ChallengeHandler) EnsureChallengeForum(
	s *discordgo.Session,
	guildID, providedForumID string,
) (forumID string, created bool, err error) {
	if s == nil {
		return providedForumID, false, nil
	}

	if id := strings.TrimSpace(providedForumID); id != "" {
		h.ensureForumTags(s, id)
		return id, false, nil
	}

	// Search existing guild Forum channels for "january-challange" or "january-challenge"
	if channels, cErr := s.GuildChannels(guildID); cErr == nil {
		for _, ch := range channels {
			if ch == nil || ch.Type != discordgo.ChannelTypeGuildForum {
				continue
			}
			norm := normalizeForumName(ch.Name)
			if norm == "january-challange" || norm == "january-challenge" || norm == "januarychallange" || norm == "januarychallenge" {
				h.ensureForumTags(s, ch.ID)
				return ch.ID, false, nil
			}
		}
	}

	// Auto-create the "january-challange" Forum channel
	createdCh, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:  DefaultChallengeForumName,
		Type:  discordgo.ChannelTypeGuildForum,
		Topic: "🌙 January 30-Day Tasking Challenge — Check the pinned Guide & Daily Prompts, then create a Forum Post starting with the Daily Code to submit!",
	})
	if err != nil {
		return "", false, fmt.Errorf("creating '%s' forum channel: %w", DefaultChallengeForumName, err)
	}

	h.ensureForumTags(s, createdCh.ID)
	if h.cache != nil {
		h.cache.SetChannel(createdCh.ID, createdCh.Name)
	}
	return createdCh.ID, true, nil
}

// ensureForumTags merges our status tags onto a Forum channel (preserving any existing tags)
// and caches their IDs in memory.
func (h *ChallengeHandler) ensureForumTags(s *discordgo.Session, forumID string) {
	if s == nil || forumID == "" {
		return
	}
	ch, err := s.Channel(forumID)
	if err != nil || ch == nil || ch.Type != discordgo.ChannelTypeGuildForum {
		return
	}

	existingByName := make(map[string]discordgo.ForumTag, len(ch.AvailableTags))
	merged := make([]discordgo.ForumTag, 0, len(ch.AvailableTags)+len(defaultForumTags))
	for _, t := range ch.AvailableTags {
		existingByName[strings.ToLower(strings.TrimSpace(t.Name))] = t
		merged = append(merged, t)
	}

	added := false
	for _, want := range defaultForumTags {
		if _, ok := existingByName[strings.ToLower(want.Name)]; !ok && len(merged) < 20 {
			merged = append(merged, want)
			added = true
		}
	}

	if added {
		if updated, editErr := s.ChannelEditComplex(forumID, &discordgo.ChannelEdit{
			AvailableTags: &merged,
		}); editErr == nil && updated != nil {
			h.cacheForumTags(forumID, updated.AvailableTags)
			return
		}
	}
	h.cacheForumTags(forumID, ch.AvailableTags)
}

func (h *ChallengeHandler) cacheForumTags(forumID string, tags []discordgo.ForumTag) {
	tagMap := make(map[string]string, len(tags))
	for _, t := range tags {
		if t.ID != "" {
			tagMap[strings.ToLower(strings.TrimSpace(t.Name))] = t.ID
		}
	}
	h.forumMu.Lock()
	if h.forumTags == nil {
		h.forumTags = make(map[string]map[string]string)
	}
	h.forumTags[forumID] = tagMap
	h.forumMu.Unlock()
}

func (h *ChallengeHandler) lookupForumTagID(s *discordgo.Session, forumID, tagName string) string {
	key := strings.ToLower(strings.TrimSpace(tagName))
	if forumID == "" || key == "" {
		return ""
	}

	h.forumMu.RLock()
	if tags, ok := h.forumTags[forumID]; ok {
		id := tags[key]
		h.forumMu.RUnlock()
		return id
	}
	h.forumMu.RUnlock()

	if s != nil {
		if ch, err := s.Channel(forumID); err == nil && ch != nil && ch.Type == discordgo.ChannelTypeGuildForum {
			h.cacheForumTags(forumID, ch.AvailableTags)
			h.forumMu.RLock()
			id := h.forumTags[forumID][key]
			h.forumMu.RUnlock()
			return id
		}
	}
	return ""
}

func (h *ChallengeHandler) applyForumThreadTag(s *discordgo.Session, forumID, threadID, tagName string) {
	if s == nil || forumID == "" || threadID == "" || tagName == "" {
		return
	}
	tagID := h.lookupForumTagID(s, forumID, tagName)
	if tagID == "" {
		return
	}
	tags := []string{tagID}
	_, _ = s.ChannelEditComplex(threadID, &discordgo.ChannelEdit{
		AppliedTags: &tags,
	})
}

func (h *ChallengeHandler) isForumChannel(s *discordgo.Session, channelID string) bool {
	if s == nil || channelID == "" {
		return false
	}
	h.forumMu.RLock()
	if isForum, ok := h.forumChannelCache[channelID]; ok {
		h.forumMu.RUnlock()
		return isForum
	}
	h.forumMu.RUnlock()

	if s.State != nil {
		if ch, err := s.State.Channel(channelID); err == nil && ch != nil {
			res := ch.Type == discordgo.ChannelTypeGuildForum
			h.setForumChannelCache(channelID, res)
			return res
		}
	}
	if ch, err := s.Channel(channelID); err == nil && ch != nil {
		res := ch.Type == discordgo.ChannelTypeGuildForum
		h.setForumChannelCache(channelID, res)
		return res
	}
	return false
}

func (h *ChallengeHandler) setForumChannelCache(channelID string, isForum bool) {
	h.forumMu.Lock()
	if h.forumChannelCache == nil {
		h.forumChannelCache = make(map[string]bool)
	}
	h.forumChannelCache[channelID] = isForum
	h.forumMu.Unlock()
}

func (h *ChallengeHandler) recordForumThread(threadID, parentID, name string) {
	if threadID == "" || parentID == "" {
		return
	}
	h.forumMu.Lock()
	if h.forumThreads == nil {
		h.forumThreads = make(map[string]forumThreadInfo)
	}
	h.forumThreads[threadID] = forumThreadInfo{
		ParentID: parentID,
		Name:     name,
	}
	h.forumMu.Unlock()
}

func (h *ChallengeHandler) getForumThread(threadID string) (forumThreadInfo, bool) {
	h.forumMu.RLock()
	defer h.forumMu.RUnlock()
	info, ok := h.forumThreads[threadID]
	return info, ok
}

func normalizeForumName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	lower = strings.TrimFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	return strings.ReplaceAll(lower, " ", "-")
}
