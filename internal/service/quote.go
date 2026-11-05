package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// QuoteDiscord defines the subset of the Discord API required by QuoteService.
type QuoteDiscord interface {
	UpdateCustomStatus(status string) error
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
	ChannelMessageEditComplex(m *discordgo.MessageEdit, options ...discordgo.RequestOption) (*discordgo.Message, error)
	ChannelMessage(channelID, messageID string, options ...discordgo.RequestOption) (*discordgo.Message, error)
}

// QuoteService coordinates questionable quote submissions, community voting,
// weekly winner calculation, and bot custom status presence updates.
type QuoteService struct {
	repo   domain.QuoteRepository
	audit  domain.AuditRepository
	logger *slog.Logger
	now    func() time.Time

	mu             sync.Mutex
	discord        QuoteDiscord
	guildID        string
	channelID      string
	activeWinnerID string
	activeStatus   string
	lastRolloverAt time.Time
}

// NewQuoteService constructs a new QuoteService.
func NewQuoteService(repo domain.QuoteRepository, audit domain.AuditRepository, logger *slog.Logger) *QuoteService {
	if logger == nil {
		logger = slog.Default()
	}
	return &QuoteService{
		repo:   repo,
		audit:  audit,
		logger: logger,
		now:    time.Now,
	}
}

// SetNow overrides the clock provider (for unit testing).
func (s *QuoteService) SetNow(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = fn
}

// SetDiscord attaches the Discord client.
func (s *QuoteService) SetDiscord(d QuoteDiscord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discord = d
}

// Init loads the configuration, restores active status presence on the bot, and starts the weekly timer.
func (s *QuoteService) Init(ctx context.Context, d QuoteDiscord, guildID, defaultChannelID string) error {
	s.mu.Lock()
	s.discord = d
	s.guildID = guildID
	if strings.TrimSpace(defaultChannelID) != "" {
		s.channelID = strings.TrimSpace(defaultChannelID)
	}
	s.mu.Unlock()

	if s.repo != nil {
		cfg, err := s.repo.GetConfig(ctx, guildID)
		if err != nil {
			s.logger.Warn("failed to load quote config from database", "guild_id", guildID, "error", err)
		} else if cfg != nil {
			s.mu.Lock()
			if cfg.ChannelID != "" {
				s.channelID = cfg.ChannelID
			}
			s.activeWinnerID = cfg.ActiveWinnerQuoteID
			s.activeStatus = cfg.ActiveStatusText
			s.lastRolloverAt = cfg.LastRolloverAt
			statusText := s.activeStatus
			s.mu.Unlock()

			// Restore bot's custom status on startup if a winning quote exists
			if d != nil && strings.TrimSpace(statusText) != "" {
				if sErr := d.UpdateCustomStatus(statusText); sErr != nil {
					s.logger.Warn("failed to restore bot custom status on startup", "status", statusText, "error", sErr)
				} else {
					s.logger.Info("restored bot custom status from winning quote", "status", statusText)
				}
			}
		}
	}

	go s.runWeeklyRolloverWorker(ctx)
	return nil
}

// Config returns a snapshot of the current quote configuration.
func (s *QuoteService) Config() domain.QuoteConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return domain.QuoteConfig{
		GuildID:             s.guildID,
		ChannelID:           s.channelID,
		ActiveWinnerQuoteID: s.activeWinnerID,
		ActiveStatusText:    s.activeStatus,
		LastRolloverAt:      s.lastRolloverAt,
	}
}

// SetChannelID updates and persists the Hall of Fame channel ID.
func (s *QuoteService) SetChannelID(ctx context.Context, guildID, channelID string) error {
	s.mu.Lock()
	if guildID != "" {
		s.guildID = guildID
	}
	s.channelID = strings.TrimSpace(channelID)
	cfg := &domain.QuoteConfig{
		GuildID:             s.guildID,
		ChannelID:           s.channelID,
		ActiveWinnerQuoteID: s.activeWinnerID,
		ActiveStatusText:    s.activeStatus,
		LastRolloverAt:      s.lastRolloverAt,
	}
	s.mu.Unlock()

	if s.repo != nil {
		return s.repo.SaveConfig(ctx, cfg)
	}
	return nil
}

// ChannelID returns the configured Hall of Fame channel ID.
func (s *QuoteService) ChannelID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channelID
}

// SubmitTextQuote records a questionable quote from an existing Discord text message and posts it to the Hall of Fame.
func (s *QuoteService) SubmitTextQuote(
	ctx context.Context,
	guildID, submitterID, submitterName, authorID, authorName, content, channelID, messageID, messageURL, contextNotes string,
) (*domain.Quote, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, domain.ErrQuoteContentEmpty
	}

	now := s.now().UTC()
	q := &domain.Quote{
		GuildID:          guildID,
		Content:          content,
		AuthorID:         authorID,
		AuthorName:       authorName,
		SubmitterID:      submitterID,
		SubmitterName:    submitterName,
		SourceType:       domain.QuoteSourceText,
		SourceChannelID:  channelID,
		SourceMessageID:  messageID,
		SourceMessageURL: messageURL,
		ContextNotes:     strings.TrimSpace(contextNotes),
		VoteCount:        0,
		WeekStart:        domain.StartOfWeek(now),
		IsWinner:         false,
		CreatedAt:        now,
	}

	return s.createAndPublishQuote(ctx, q)
}

// SubmitVoiceQuote records a questionable quote uttered on a voice call and posts it to the Hall of Fame.
func (s *QuoteService) SubmitVoiceQuote(
	ctx context.Context,
	guildID, submitterID, submitterName, authorID, authorName, content, contextNotes string,
) (*domain.Quote, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, domain.ErrQuoteContentEmpty
	}
	if strings.TrimSpace(authorID) == "" && strings.TrimSpace(authorName) == "" {
		return nil, domain.ErrAuthorRequired
	}

	now := s.now().UTC()
	q := &domain.Quote{
		GuildID:       guildID,
		Content:       content,
		AuthorID:      authorID,
		AuthorName:    authorName,
		SubmitterID:   submitterID,
		SubmitterName: submitterName,
		SourceType:    domain.QuoteSourceVoice,
		ContextNotes:  strings.TrimSpace(contextNotes),
		VoteCount:     0,
		WeekStart:     domain.StartOfWeek(now),
		IsWinner:      false,
		CreatedAt:     now,
	}

	return s.createAndPublishQuote(ctx, q)
}

func (s *QuoteService) createAndPublishQuote(ctx context.Context, q *domain.Quote) (*domain.Quote, error) {
	s.mu.Lock()
	hofChannelID, d := s.channelID, s.discord
	s.mu.Unlock()

	if hofChannelID == "" {
		return nil, domain.ErrQuoteChannelNotConfigured
	}

	if s.repo != nil {
		if err := s.repo.CreateQuote(ctx, q); err != nil {
			return nil, fmt.Errorf("persisting quote: %w", err)
		}
	} else if q.ID == "" {
		q.ID = fmt.Sprintf("mock-quote-%d", s.now().UnixNano())
	}

	// Post the quote to the Hall of Fame channel with interactive vote button
	if d != nil {
		msgSend := BuildQuoteHallOfFameMessage(q)
		sentMsg, err := d.ChannelMessageSendComplex(hofChannelID, msgSend)
		if err != nil {
			s.logger.Error("failed to post quote to hall of fame channel", "channel_id", hofChannelID, "error", err)
		} else if sentMsg != nil {
			q.HallOfFameMessageID = sentMsg.ID
			if s.repo != nil {
				_ = s.repo.UpdateHallOfFameMessageID(ctx, q.ID, sentMsg.ID)
			}
		}
	}

	s.logAudit(ctx, q.SubmitterID, q.AuthorID, "quote_submit")
	return q, nil
}

// Vote casts or withdraws a community vote for a questionable quote.
func (s *QuoteService) Vote(ctx context.Context, quoteID, voterID, guildID string) (bool, int, *domain.Quote, error) {
	var q *domain.Quote
	var err error
	if s.repo != nil {
		q, err = s.repo.GetQuote(ctx, quoteID)
		if err != nil {
			return false, 0, nil, err
		}
	} else {
		q = &domain.Quote{ID: quoteID, GuildID: guildID, VoteCount: 0}
	}

	// Prevent self-voting
	if q.AuthorID != "" && voterID == q.AuthorID {
		return false, 0, q, domain.ErrSelfVoteNotAllowed
	}

	voted := true
	newCount := q.VoteCount + 1
	if s.repo != nil {
		v, count, vErr := s.repo.ToggleVote(ctx, quoteID, voterID, guildID)
		if vErr != nil {
			return false, 0, q, vErr
		}
		voted = v
		newCount = count
		q.VoteCount = newCount
	}

	// Update the message in the Hall of Fame channel in-place
	s.mu.Lock()
	hofChannelID, d := s.channelID, s.discord
	s.mu.Unlock()

	if d != nil && q.HallOfFameMessageID != "" && hofChannelID != "" {
		embed := BuildQuoteEmbed(q)
		components := BuildQuoteVoteComponents(q.ID, newCount)
		_, _ = d.ChannelMessageEditComplex(&discordgo.MessageEdit{
			ID:         q.HallOfFameMessageID,
			Channel:    hofChannelID,
			Embeds:     &[]*discordgo.MessageEmbed{embed},
			Components: &components,
		})
	}

	return voted, newCount, q, nil
}

// GetQuote retrieves a quote by ID.
func (s *QuoteService) GetQuote(ctx context.Context, quoteID string) (*domain.Quote, error) {
	if s.repo == nil {
		return nil, domain.ErrQuoteNotFound
	}
	return s.repo.GetQuote(ctx, quoteID)
}

// Leaderboard returns the top voted quotes for a given week.
func (s *QuoteService) Leaderboard(ctx context.Context, guildID string, weekStart time.Time, limit int) ([]*domain.Quote, error) {
	if s.repo == nil {
		return nil, nil
	}
	return s.repo.GetWeeklyLeaderboard(ctx, guildID, weekStart, limit)
}

// RolloverWeek computes the winning quote for the target week, marks it as winner,
// sets the bot's Discord custom status, and posts an announcement to the Hall of Fame.
func (s *QuoteService) RolloverWeek(ctx context.Context, guildID string, targetWeekStart time.Time) (*domain.Quote, string, error) {
	if s.repo == nil {
		return nil, "", nil
	}

	topQuote, err := s.repo.GetTopQuoteForWeek(ctx, guildID, targetWeekStart)
	if err != nil {
		return nil, "", fmt.Errorf("fetching top quote for week %v: %w", targetWeekStart, err)
	}

	if topQuote == nil {
		s.logger.Info("no quotes with votes found for week rollover", "week_start", targetWeekStart.Format(time.RFC3339))
		return nil, "", nil
	}

	// Format author name for status
	authorLabel := topQuote.AuthorName
	if authorLabel == "" && topQuote.AuthorID != "" {
		authorLabel = fmt.Sprintf("<@%s>", topQuote.AuthorID)
	}

	statusText := domain.FormatQuoteStatus(topQuote.Content, authorLabel)

	if err := s.repo.MarkWinner(ctx, guildID, topQuote.ID, statusText); err != nil {
		return nil, "", fmt.Errorf("marking winning quote in database: %w", err)
	}

	s.mu.Lock()
	s.activeWinnerID = topQuote.ID
	s.activeStatus = statusText
	s.lastRolloverAt = s.now().UTC()
	hofChannelID, d := s.channelID, s.discord
	s.mu.Unlock()

	// Update bot's custom presence status on Discord
	if d != nil {
		if sErr := d.UpdateCustomStatus(statusText); sErr != nil {
			s.logger.Warn("failed to update bot custom status for winning quote", "status", statusText, "error", sErr)
		} else {
			s.logger.Info("updated bot custom status for winning quote of the week", "status", statusText, "quote_id", topQuote.ID)
		}

		// Post winner announcement in the Hall of Fame channel
		if hofChannelID != "" {
			announceEmbed := BuildWeeklyWinnerEmbed(topQuote, statusText)
			_, _ = d.ChannelMessageSendComplex(hofChannelID, &discordgo.MessageSend{
				Embeds: []*discordgo.MessageEmbed{announceEmbed},
			})
		}
	}

	s.logAudit(ctx, "system:quote_rollover", topQuote.ID, "quote_winner_crowned")
	return topQuote, statusText, nil
}

// SetWinnerStatus allows staff to manually set a quote as the active winner and update the bot status.
func (s *QuoteService) SetWinnerStatus(ctx context.Context, guildID, quoteID, actorID string) (*domain.Quote, string, error) {
	if s.repo == nil {
		return nil, "", domain.ErrQuoteNotFound
	}
	q, err := s.repo.GetQuote(ctx, quoteID)
	if err != nil {
		return nil, "", err
	}

	authorLabel := q.AuthorName
	if authorLabel == "" && q.AuthorID != "" {
		authorLabel = fmt.Sprintf("<@%s>", q.AuthorID)
	}

	statusText := domain.FormatQuoteStatus(q.Content, authorLabel)
	if err := s.repo.MarkWinner(ctx, guildID, q.ID, statusText); err != nil {
		return nil, "", err
	}

	s.mu.Lock()
	s.activeWinnerID = q.ID
	s.activeStatus = statusText
	d, hofChan := s.discord, s.channelID
	s.mu.Unlock()

	if d != nil {
		_ = d.UpdateCustomStatus(statusText)
		if hofChan != "" {
			announceEmbed := BuildWeeklyWinnerEmbed(q, statusText)
			_, _ = d.ChannelMessageSendComplex(hofChan, &discordgo.MessageSend{
				Embeds: []*discordgo.MessageEmbed{announceEmbed},
			})
		}
	}

	s.logAudit(ctx, actorID, q.ID, "quote_manual_winner")
	return q, statusText, nil
}

func (s *QuoteService) runWeeklyRolloverWorker(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := s.now().UTC()
			s.mu.Lock()
			guildID := s.guildID
			lastRollover := s.lastRolloverAt
			s.mu.Unlock()

			if guildID == "" {
				continue
			}

			// Rollover if at least 6.5 days have elapsed since last rollover and we are in a new week
			currentWeekStart := domain.StartOfWeek(now)
			lastWeekStart := domain.StartOfWeek(lastRollover)

			if currentWeekStart.After(lastWeekStart) && now.Sub(lastRollover) >= 6*24*time.Hour {
				// Evaluate the previous week's winner
				evalWeek := lastWeekStart
				if _, _, err := s.RolloverWeek(ctx, guildID, evalWeek); err != nil {
					s.logger.Warn("weekly quote rollover failed", "guild_id", guildID, "week", evalWeek, "error", err)
				}
			}
		}
	}
}

func (s *QuoteService) logAudit(ctx context.Context, actorID, targetID, action string) {
	if s.audit == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = s.audit.LogAudit(auditCtx, actorID, targetID, action)
}

// BuildQuoteHallOfFameMessage creates the full MessageSend payload for a quote post.
func BuildQuoteHallOfFameMessage(q *domain.Quote) *discordgo.MessageSend {
	embed := BuildQuoteEmbed(q)
	components := BuildQuoteVoteComponents(q.ID, q.VoteCount)
	return &discordgo.MessageSend{
		Embeds:     []*discordgo.MessageEmbed{embed},
		Components: components,
	}
}

// BuildQuoteEmbed formats the quote into a clean, on-brand Hall of Fame embed.
func BuildQuoteEmbed(q *domain.Quote) *discordgo.MessageEmbed {
	authorDisplay := q.AuthorName
	if q.AuthorID != "" {
		authorDisplay = fmt.Sprintf("<@%s>", q.AuthorID)
	}

	sourceDisplay := "🎙️ Voice Call / VC"
	if q.SourceType == domain.QuoteSourceText {
		if q.SourceMessageURL != "" {
			sourceDisplay = fmt.Sprintf("💬 Text Chat • [Jump to Message](%s)", q.SourceMessageURL)
		} else if q.SourceChannelID != "" {
			sourceDisplay = fmt.Sprintf("💬 Text Chat in <#%s>", q.SourceChannelID)
		} else {
			sourceDisplay = "💬 Text Chat"
		}
	}

	fields := []*discordgo.MessageEmbedField{
		{
			Name:   "🗣️ Speaker",
			Value:  authorDisplay,
			Inline: true,
		},
		{
			Name:   "📝 Quoted By",
			Value:  fmt.Sprintf("<@%s>", q.SubmitterID),
			Inline: true,
		},
		{
			Name:   "📍 Source",
			Value:  sourceDisplay,
			Inline: true,
		},
	}

	if q.ContextNotes != "" {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:   "💭 Context / Notes",
			Value:  fmt.Sprintf("*“%s”*", q.ContextNotes),
			Inline: false,
		})
	}

	fields = append(fields, &discordgo.MessageEmbedField{
		Name:   "⭐ Community Votes",
		Value:  fmt.Sprintf("**%d** vote(s)", q.VoteCount),
		Inline: false,
	})

	return &discordgo.MessageEmbed{
		Title:       "🏆  Questionable Quote Hall of Fame",
		Description: fmt.Sprintf("# *“%s”*", q.Content),
		Color:       0xF1C40F, // Gold
		Fields:      fields,
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Quote Hall of Fame • Winning quote becomes the bot's weekly status!",
		},
		Timestamp: q.CreatedAt.Format(time.RFC3339),
	}
}

// BuildQuoteVoteComponents generates the interactive vote button row.
func BuildQuoteVoteComponents(quoteID string, voteCount int) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.Button{
					CustomID: fmt.Sprintf("btn_quote_vote:%s", quoteID),
					Label:    fmt.Sprintf("⭐ Vote (%d)", voteCount),
					Style:    discordgo.PrimaryButton,
					Emoji:    &discordgo.ComponentEmoji{Name: "⭐"},
				},
			},
		},
	}
}

// BuildWeeklyWinnerEmbed constructs the announcement embed when a weekly winner is chosen.
func BuildWeeklyWinnerEmbed(q *domain.Quote, statusText string) *discordgo.MessageEmbed {
	authorDisplay := q.AuthorName
	if q.AuthorID != "" {
		authorDisplay = fmt.Sprintf("<@%s>", q.AuthorID)
	}

	return &discordgo.MessageEmbed{
		Title: "🎉 🏆  Winning Quote of the Week!  🏆 🎉",
		Description: fmt.Sprintf(
			"The community has voted and the most wild, out-of-context quote has been crowned!\n\n"+
				"# *“%s”*\n"+
				"— %s\n\n"+
				"━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n"+
				"🤖 **Bot Status Update:**\n"+
				"This quote is now the bot's **Discord Status** for the entire week!\n`%s`",
			q.Content, authorDisplay, statusText,
		),
		Color: 0xF1C40F, // Bright Gold
		Fields: []*discordgo.MessageEmbedField{
			{
				Name:   "Speaker",
				Value:  authorDisplay,
				Inline: true,
			},
			{
				Name:   "Submitted By",
				Value:  fmt.Sprintf("<@%s>", q.SubmitterID),
				Inline: true,
			},
			{
				Name:   "Final Votes",
				Value:  fmt.Sprintf("⭐ **%d** votes", q.VoteCount),
				Inline: true,
			},
		},
		Footer: &discordgo.MessageEmbedFooter{
			Text: "Syn Quote Hall of Fame • Weekly Winner",
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
