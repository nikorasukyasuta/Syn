package challenge

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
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

// EnsureCompletionRole resolves an explicitly provided role ID, discovers an existing
// "Utopia Ascendant" role in the guild, or auto-creates "Utopia Ascendant" if missing.
func (h *ChallengeHandler) EnsureCompletionRole(
	s *discordgo.Session,
	guildID, providedRoleID string,
) (roleID string, created bool, err error) {
	if id := strings.TrimSpace(providedRoleID); id != "" {
		return id, false, nil
	}
	if s == nil {
		return "", false, nil
	}

	targetNorm := strings.ToLower(domain.DefaultChallengeCompletionRoleName)
	if h.cache != nil {
		if cachedID, ok := h.cache.GetRoleID(domain.DefaultChallengeCompletionRoleName); ok && cachedID != "" {
			return cachedID, false, nil
		}
	}

	if roles, rErr := s.GuildRoles(guildID); rErr == nil {
		for _, r := range roles {
			if r == nil {
				continue
			}
			cleaned := strings.ToLower(strings.TrimSpace(r.Name))
			if cleaned == targetNorm || strings.Contains(cleaned, targetNorm) {
				if h.cache != nil {
					h.cache.SetRole(r.ID, r.Name)
				}
				return r.ID, false, nil
			}
		}
	}

	color := 0xF1C40F // Gold
	hoist := true
	mentionable := false
	newRole, err := s.GuildRoleCreate(guildID, &discordgo.RoleParams{
		Name:        domain.DefaultChallengeCompletionRoleName,
		Color:       &color,
		Hoist:       &hoist,
		Mentionable: &mentionable,
	})
	if err != nil {
		return "", false, fmt.Errorf("creating '%s' completion role: %w", domain.DefaultChallengeCompletionRoleName, err)
	}
	if h.cache != nil {
		h.cache.SetRole(newRole.ID, newRole.Name)
	}
	return newRole.ID, true, nil
}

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
) (forumID string, parentCategoryID string, created bool, err error) {
	if s == nil {
		return providedForumID, "", false, nil
	}

	if id := strings.TrimSpace(providedForumID); id != "" {
		h.ensureForumTags(s, id)
		var parentID string
		if ch, cErr := s.Channel(id); cErr == nil && ch != nil {
			parentID = ch.ParentID
		}
		return id, parentID, false, nil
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
				return ch.ID, ch.ParentID, false, nil
			}
		}
	}

	// Auto-create the "january-challange" Forum channel
	createdCh, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:  DefaultChallengeForumName,
		Type:  discordgo.ChannelTypeGuildForum,
		Topic: "🌙 January 31-Day Tasking Challenge — Check the pinned Guide & Daily Prompts here, then post your submission with the Daily Code in Challenge Zone!",
	})
	if err != nil {
		return "", "", false, fmt.Errorf("creating '%s' forum channel: %w", DefaultChallengeForumName, err)
	}

	h.ensureForumTags(s, createdCh.ID)
	if h.cache != nil {
		h.cache.SetChannel(createdCh.ID, createdCh.Name)
	}
	return createdCh.ID, createdCh.ParentID, true, nil
}

// EnsureSubmissionsChannel resolves an explicit submissions channel, discovers an existing
// "Challenge Zone" / "challenge-zone" channel (Text channel, Forum channel, or Forum Post inside
// january-challange), or creates a "#challenge-zone" text channel alongside the prompts forum.
func (h *ChallengeHandler) EnsureSubmissionsChannel(
	s *discordgo.Session,
	guildID, parentCategoryID, promptsForumID, providedChannelID string,
) (channelID string, created bool, err error) {
	if id := strings.TrimSpace(providedChannelID); id != "" {
		if h.isForumChannel(s, id) {
			h.ensureForumTags(s, id)
		}
		return id, false, nil
	}
	if s == nil {
		return "", false, nil
	}

	isChallengeZoneName := func(raw string) bool {
		norm := normalizeForumName(raw)
		norm = strings.ReplaceAll(norm, "_", "-")
		return norm == "challenge-zone" || norm == "challengezone"
	}

	// 1. Check existing guild Text or Forum channels named "Challenge Zone" / "challenge-zone"
	if channels, cErr := s.GuildChannels(guildID); cErr == nil {
		for _, ch := range channels {
			if ch == nil {
				continue
			}
			if (ch.Type == discordgo.ChannelTypeGuildText || ch.Type == discordgo.ChannelTypeGuildForum) && isChallengeZoneName(ch.Name) {
				if ch.Type == discordgo.ChannelTypeGuildForum {
					h.ensureForumTags(s, ch.ID)
				}
				if h.cache != nil {
					h.cache.SetChannel(ch.ID, ch.Name)
				}
				return ch.ID, false, nil
			}
		}
	}

	// 2. Also check active threads / Forum Posts inside the prompts forum named "Challenge Zone"
	if activeThreads, tErr := s.GuildThreadsActive(guildID); tErr == nil && activeThreads != nil {
		for _, th := range activeThreads.Threads {
			if th == nil {
				continue
			}
			if (promptsForumID == "" || th.ParentID == promptsForumID) && isChallengeZoneName(th.Name) {
				return th.ID, false, nil
			}
		}
	}

	// 3. Auto-create "#challenge-zone" text channel (in the same category as january-challange if categorized)
	createdCh, err := s.GuildChannelCreateComplex(guildID, discordgo.GuildChannelCreateData{
		Name:     domain.DefaultChallengeSubmissionsChannelName,
		Type:     discordgo.ChannelTypeGuildText,
		ParentID: parentCategoryID,
		Topic:    "📥 Challenge Zone — Submit your daily task starting your message with the Daily Code (e.g. JAN01). A discussion thread and Staff Review Card will be created automatically!",
	})
	if err != nil {
		return "", false, fmt.Errorf("creating '%s' submissions channel: %w", domain.DefaultChallengeSubmissionsChannelName, err)
	}
	if h.cache != nil {
		h.cache.SetChannel(createdCh.ID, createdCh.Name)
	}
	return createdCh.ID, true, nil
}

func (h *ChallengeHandler) isThreadChannel(s *discordgo.Session, channelID string) bool {
	if s == nil || channelID == "" {
		return false
	}
	if s.State != nil {
		if ch, err := s.State.Channel(channelID); err == nil && ch != nil {
			return ch.IsThread()
		}
	}
	if ch, err := s.Channel(channelID); err == nil && ch != nil {
		return ch.IsThread()
	}
	return false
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
