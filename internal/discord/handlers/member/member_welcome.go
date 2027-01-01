package member

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
)

const verifiedWelcomeDedupTTL = 10 * time.Minute

type welcomeDedupTracker struct {
	mu         sync.Mutex
	inFlight   map[string]struct{}
	recentSent map[string]time.Time
}

var verifiedWelcomeDedup = &welcomeDedupTracker{
	inFlight:   make(map[string]struct{}),
	recentSent: make(map[string]time.Time),
}

// claim reserves a guild+user welcome slot so concurrent or rapid duplicate verification
// clicks cannot post multiple #general welcome messages for the same member.
func (t *welcomeDedupTracker) claim(guildID, userID string, now time.Time) bool {
	key := guildID + ":" + userID
	t.mu.Lock()
	defer t.mu.Unlock()

	for k, ts := range t.recentSent {
		if now.Sub(ts) >= verifiedWelcomeDedupTTL {
			delete(t.recentSent, k)
		}
	}
	if _, busy := t.inFlight[key]; busy {
		return false
	}
	if ts, ok := t.recentSent[key]; ok && now.Sub(ts) < verifiedWelcomeDedupTTL {
		return false
	}
	t.inFlight[key] = struct{}{}
	return true
}

func (t *welcomeDedupTracker) complete(guildID, userID string, posted bool, now time.Time) {
	key := guildID + ":" + userID
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.inFlight, key)
	if posted {
		t.recentSent[key] = now
	}
}

// SetWelcome configures the welcome channel, the personal-roles channel and the cache used to find the ticket hub.
func (h *MemberJoinHandler) SetWelcome(welcomeChannelID, rolesChannelID string, resCache *cache.ResourceCache) {
	h.welcomeChannelID = strings.TrimSpace(welcomeChannelID)
	h.rolesChannelID = strings.TrimSpace(rolesChannelID)
	h.cache = resCache
}

func (h *MemberJoinHandler) ticketHubRef() string {
	if h.cache != nil {
		if id, ok := h.cache.GetChannelID(common.DefaultTicketHubChannelName); ok {
			return "<#" + id + ">"
		}
	}
	return "the **#" + common.DefaultTicketHubChannelName + "** channel"
}

func (h *MemberJoinHandler) rolesRef() string {
	if h.rolesChannelID != "" {
		return "<#" + h.rolesChannelID + ">"
	}
	return "the roles channel"
}

// sendWelcome posts the public welcome in the welcome channel and sends a detailed DM.
func (h *MemberJoinHandler) sendWelcome(s *discordgo.Session, user *discordgo.User) {
	if s == nil || user == nil {
		return
	}
	hub, roles := h.ticketHubRef(), h.rolesRef()

	if h.welcomeChannelID != "" {
		embed := &discordgo.MessageEmbed{
			Title: "👋 Welcome!",
			Description: fmt.Sprintf("Welcome <@%s>! You currently only see a small part of the server. To unlock the rest:\n\n"+
				"**1.** Open an **18+ ID Verification** ticket in %s.\n"+
				"**2.** Complete ID verification with our team in your private ticket.\n"+
				"**3.** Choose your personal roles in %s.\n\n"+
				"We've also sent you a DM with a full walkthrough.", user.ID, hub, roles),
			Color: 0x5865F2,
		}
		_, err := s.ChannelMessageSendComplex(h.welcomeChannelID, &discordgo.MessageSend{
			Content:         fmt.Sprintf("<@%s>", user.ID),
			Embeds:          []*discordgo.MessageEmbed{embed},
			AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{user.ID}},
		})
		if err != nil {
			h.logger.Warn("failed to post welcome message", "channel_id", h.welcomeChannelID, "user_id", user.ID, "error", err)
		}
	}

	dm, err := s.UserChannelCreate(user.ID)
	if err != nil {
		h.logger.Debug("could not open DM for welcome message", "user_id", user.ID, "error", err)
		return
	}
	dmEmbed := &discordgo.MessageEmbed{
		Title: "👋 Welcome to the server!",
		Description: "You've joined with the **Unverified** role, so only the welcome areas are visible for now. " +
			"Here is how to get full access:",
		Color: 0x5865F2,
		Fields: []*discordgo.MessageEmbedField{
			{Name: "1. Open an ID Verification ticket", Value: fmt.Sprintf("Go to %s and press the **18+ ID Verification** button. A private ticket channel is created just for you and our verification team.", hub)},
			{Name: "2. Complete ID verification", Value: "Follow the instructions in your ticket. Only the verification team can see it, and ID photos are not retained once the review is finished."},
			{Name: "3. Choose your personal roles", Value: fmt.Sprintf("Once approved, visit %s to pick the roles that describe you, such as your DM preference. Please set these so others know how to approach you.", roles)},
			{Name: "Good to know", Value: "Please read the server rules, respect everyone's boundaries and consent, and use `/red` or the 🛑 reaction if you ever need to stop an interaction. Open a support ticket any time if you need help."},
		},
	}
	if _, err := s.ChannelMessageSendComplex(dm.ID, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{dmEmbed}}); err != nil {
		h.logger.Debug("could not send welcome DM (DMs may be closed)", "user_id", user.ID, "error", err)
	}
}

// SendVerifiedWelcome posts the second welcome message in #general when a member completes
// 18+ ID Verification, announcing to the community that they have verified and joined the server
// and pointing them toward #more-kink-roles and #about-me.
func (h *MemberJoinHandler) SendVerifiedWelcome(s *discordgo.Session, guildID, targetUserID string) {
	if h == nil {
		return
	}
	if strings.TrimSpace(guildID) == "" {
		guildID = h.guildID
	}
	SendVerifiedGeneralWelcome(s, h.cache, guildID, targetUserID, h.rolesChannelID, h.logger)
}

// SendVerifiedGeneralWelcome posts the second (post-ID-verification) welcome announcement
// in the server's #general text chat, announcing that the member has verified and joined the server
// and directing them to #more-kink-roles and #about-me.
func SendVerifiedGeneralWelcome(
	s *discordgo.Session,
	resCache *cache.ResourceCache,
	guildID, targetUserID, fallbackRolesChannelID string,
	logger *slog.Logger,
) {
	if s == nil || strings.TrimSpace(guildID) == "" || strings.TrimSpace(targetUserID) == "" {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}

	now := time.Now().UTC()
	if !verifiedWelcomeDedup.claim(guildID, targetUserID, now) {
		logger.Info("skipping duplicate ID-verified welcome announcement in general chat",
			"guild_id", guildID,
			"user_id", targetUserID,
		)
		return
	}
	posted := false
	defer func() {
		verifiedWelcomeDedup.complete(guildID, targetUserID, posted, time.Now().UTC())
	}()

	// Load guild text channels once (rather than hitting GuildChannels 3 times sequentially)
	textChannels := loadGuildTextChannels(s, resCache, guildID)

	generalChID := resolveTextChannelFromMap(
		textChannels,
		resCache,
		[]string{"general", "general-chat", "main-chat", "lounge", "chat"},
		[]string{"general"},
	)
	if generalChID == "" {
		logger.Debug("no general chat channel found for ID-verified welcome announcement", "guild_id", guildID, "user_id", targetUserID)
		return
	}

	moreKinkRolesChID := resolveTextChannelFromMap(
		textChannels,
		resCache,
		[]string{"more-kink-roles", "more_kink_roles", "kink-roles", "more-roles"},
		[]string{"more-kink-roles", "kink-roles"},
	)
	if moreKinkRolesChID == "" && strings.TrimSpace(fallbackRolesChannelID) != "" {
		moreKinkRolesChID = strings.TrimSpace(fallbackRolesChannelID)
	}
	moreKinkRolesRef := "**#more-kink-roles**"
	if moreKinkRolesChID != "" {
		moreKinkRolesRef = "<#" + moreKinkRolesChID + ">"
	}

	aboutMeChID := resolveTextChannelFromMap(
		textChannels,
		resCache,
		[]string{"about-me", "about_me", "aboutme", "introductions", "intros"},
		[]string{"about-me", "about_me"},
	)
	aboutMeRef := "**#about-me**"
	if aboutMeChID != "" {
		aboutMeRef = "<#" + aboutMeChID + ">"
	}

	embed := &discordgo.MessageEmbed{
		Title: "🌙 Member Verified & Joined — Welcome to Kink Utopia!",
		Description: fmt.Sprintf(
			"🎉 **<@%s> has completed 18+ ID Verification and officially joined the server!**\n\n"+
				"Everyone give them a warm welcome to **Kink Utopia**! 🌙\n\n"+
				"✨ **Next Steps to Get Settled In:**\n"+
				"• 🎭 Visit %s to pick up your additional kink & community roles.\n"+
				"• 📖 Head over to %s to introduce yourself so the community can get to know you!\n\n"+
				"*Make yourself at home, join the conversation, and enjoy exploring Utopia!*",
			targetUserID,
			moreKinkRolesRef,
			aboutMeRef,
		),
		Color: 0x9B59B6,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Kink Utopia • 18+ Verified Community Welcome",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	_, err := s.ChannelMessageSendComplex(generalChID, &discordgo.MessageSend{
		Content:         fmt.Sprintf("🎉 <@%s> has **Verified and Joined** the server! Welcome to **Kink Utopia**! 🌙", targetUserID),
		Embeds:          []*discordgo.MessageEmbed{embed},
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{targetUserID}},
	})
	if err != nil {
		logger.Warn("failed to post ID-verified welcome announcement in general chat",
			"guild_id", guildID,
			"channel_id", generalChID,
			"user_id", targetUserID,
			"error", err,
		)
		return
	}
	posted = true

	logger.Info("posted ID-verified welcome announcement in general chat",
		"guild_id", guildID,
		"channel_id", generalChID,
		"user_id", targetUserID,
	)
}

func loadGuildTextChannels(
	s *discordgo.Session,
	resCache *cache.ResourceCache,
	guildID string,
) map[string]string {
	if s == nil || guildID == "" {
		return nil
	}
	var channels []*discordgo.Channel
	if s.State != nil {
		if g, err := s.State.Guild(guildID); err == nil && g != nil && len(g.Channels) > 0 {
			channels = g.Channels
		}
	}
	if len(channels) == 0 {
		if fetched, err := s.GuildChannels(guildID); err == nil && len(fetched) > 0 {
			channels = fetched
			if resCache != nil {
				resCache.SyncChannels(fetched)
			}
		}
	}
	if len(channels) == 0 {
		return nil
	}
	textMap := make(map[string]string, len(channels))
	for _, ch := range channels {
		if ch == nil || ch.Type != discordgo.ChannelTypeGuildText {
			continue
		}
		textMap[ch.ID] = ch.Name
	}
	return textMap
}

func resolveTextChannelFromMap(
	textMap map[string]string,
	resCache *cache.ResourceCache,
	exactCandidates []string,
	substringCandidates []string,
) string {
	// 1. Prefer live guild channels filtered strictly to guild text channels so a Category
	// or Voice channel named "General" is never mistaken for the #general text channel.
	if len(textMap) > 0 {
		if id := matchChannelMap(textMap, exactCandidates, substringCandidates); id != "" {
			return id
		}
	}

	// 2. Fallback to resource cache (e.g. in unit tests or when guild channel list isn't populated)
	if resCache != nil {
		for _, cand := range exactCandidates {
			if id, ok := resCache.GetChannelID(cand); ok && id != "" {
				return id
			}
		}
		if id := matchChannelMap(resCache.GetAllChannels(), exactCandidates, substringCandidates); id != "" {
			return id
		}
	}

	return ""
}

func matchChannelMap(
	channelsByID map[string]string,
	exactCandidates []string,
	substringCandidates []string,
) string {
	if len(channelsByID) == 0 {
		return ""
	}

	// Pass 1: Exact match after stripping decorative emoji/symbol prefixes
	for _, cand := range exactCandidates {
		normCand := stripChannelDecorations(cand)
		for id, rawName := range channelsByID {
			cleaned := stripChannelDecorations(rawName)
			if cleaned == normCand {
				return id
			}
		}
	}

	// Pass 2: Substring match (excluding ticket, verification, log, or honeypot channels)
	for _, sub := range substringCandidates {
		normSub := stripChannelDecorations(sub)
		for id, rawName := range channelsByID {
			cleaned := stripChannelDecorations(rawName)
			if isExcludedSystemChannelName(cleaned) {
				continue
			}
			if strings.Contains(cleaned, normSub) {
				return id
			}
		}
	}

	return ""
}

func stripChannelDecorations(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.TrimFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func isExcludedSystemChannelName(cleaned string) bool {
	for _, ex := range []string{"ticket", "verify", "verif", "log", "honeypot", "staff", "mod", "admin", "audit"} {
		if strings.Contains(cleaned, ex) {
			return true
		}
	}
	return false
}
