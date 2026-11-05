package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

type fakeQuoteRepo struct {
	mu     sync.Mutex
	config *domain.QuoteConfig
	quotes map[string]*domain.Quote
	votes  map[string]map[string]bool // quoteID -> userID -> true
	nextID int
}

func newFakeQuoteRepo() *fakeQuoteRepo {
	return &fakeQuoteRepo{
		quotes: make(map[string]*domain.Quote),
		votes:  make(map[string]map[string]bool),
		nextID: 1,
	}
}

func (r *fakeQuoteRepo) SaveConfig(_ context.Context, cfg *domain.QuoteConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cfg
	r.config = &cp
	return nil
}

func (r *fakeQuoteRepo) GetConfig(_ context.Context, _ string) (*domain.QuoteConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.config == nil {
		return nil, nil
	}
	cp := *r.config
	return &cp, nil
}

func (r *fakeQuoteRepo) CreateQuote(_ context.Context, q *domain.Quote) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q.ID == "" {
		q.ID = fmt.Sprintf("quote-%d", r.nextID)
		r.nextID++
	}
	cp := *q
	r.quotes[q.ID] = &cp
	return nil
}

func (r *fakeQuoteRepo) GetQuote(_ context.Context, id string) (*domain.Quote, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q, ok := r.quotes[id]
	if !ok {
		return nil, domain.ErrQuoteNotFound
	}
	cp := *q
	return &cp, nil
}

func (r *fakeQuoteRepo) GetQuoteByMessageID(_ context.Context, messageID string) (*domain.Quote, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, q := range r.quotes {
		if q.SourceMessageID == messageID {
			cp := *q
			return &cp, nil
		}
	}
	return nil, domain.ErrQuoteNotFound
}

func (r *fakeQuoteRepo) UpdateHallOfFameMessageID(_ context.Context, id, messageID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q, ok := r.quotes[id]; ok {
		q.HallOfFameMessageID = messageID
	}
	return nil
}

func (r *fakeQuoteRepo) ToggleVote(_ context.Context, quoteID, userID, _ string) (bool, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q, ok := r.quotes[quoteID]
	if !ok {
		return false, 0, domain.ErrQuoteNotFound
	}

	userVotes, ok := r.votes[quoteID]
	if !ok {
		userVotes = make(map[string]bool)
		r.votes[quoteID] = userVotes
	}

	if userVotes[userID] {
		delete(userVotes, userID)
		q.VoteCount--
		return false, q.VoteCount, nil
	}

	userVotes[userID] = true
	q.VoteCount++
	return true, q.VoteCount, nil
}

func (r *fakeQuoteRepo) HasVoted(_ context.Context, quoteID, userID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	userVotes, ok := r.votes[quoteID]
	if !ok {
		return false, nil
	}
	return userVotes[userID], nil
}

func (r *fakeQuoteRepo) GetWeeklyLeaderboard(_ context.Context, _ string, _ time.Time, _ int) ([]*domain.Quote, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []*domain.Quote
	for _, q := range r.quotes {
		cp := *q
		list = append(list, &cp)
	}
	return list, nil
}

func (r *fakeQuoteRepo) GetTopQuoteForWeek(_ context.Context, _ string, _ time.Time) (*domain.Quote, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var top *domain.Quote
	for _, q := range r.quotes {
		if q.VoteCount <= 0 {
			continue
		}
		if top == nil || q.VoteCount > top.VoteCount {
			cp := *q
			top = &cp
		}
	}
	return top, nil
}

func (r *fakeQuoteRepo) MarkWinner(_ context.Context, guildID, quoteID, statusText string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q, ok := r.quotes[quoteID]; ok {
		q.IsWinner = true
	}
	if r.config == nil {
		r.config = &domain.QuoteConfig{GuildID: guildID}
	}
	r.config.ActiveWinnerQuoteID = quoteID
	r.config.ActiveStatusText = statusText
	return nil
}

func (r *fakeQuoteRepo) DeleteQuote(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.quotes, id)
	delete(r.votes, id)
	return nil
}

type fakeQuoteDiscord struct {
	mu           sync.Mutex
	status       string
	sentMessages []*discordgo.MessageSend
	editedMsgs   []*discordgo.MessageEdit
	nextMsgID    int
}

func newFakeQuoteDiscord() *fakeQuoteDiscord {
	return &fakeQuoteDiscord{
		nextMsgID: 100,
	}
}

func (d *fakeQuoteDiscord) UpdateCustomStatus(status string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.status = status
	return nil
}

func (d *fakeQuoteDiscord) ChannelMessageSendComplex(_ string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sentMessages = append(d.sentMessages, data)
	d.nextMsgID++
	return &discordgo.Message{
		ID: fmt.Sprintf("discord-msg-%d", d.nextMsgID),
	}, nil
}

func (d *fakeQuoteDiscord) ChannelMessageEditComplex(m *discordgo.MessageEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.editedMsgs = append(d.editedMsgs, m)
	return &discordgo.Message{
		ID: m.ID,
	}, nil
}

func (d *fakeQuoteDiscord) ChannelMessage(_, messageID string, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	return &discordgo.Message{
		ID:      messageID,
		Content: "Original Discord Message Content",
		Author: &discordgo.User{
			ID:       "target-author-123",
			Username: "TargetUser",
		},
	}, nil
}

func TestQuoteService_SubmitTextQuote(t *testing.T) {
	repo := newFakeQuoteRepo()
	d := newFakeQuoteDiscord()
	svc := NewQuoteService(repo, nil, nil)

	ctx := context.Background()

	// Error when channel is unconfigured
	_, err := svc.SubmitTextQuote(ctx, "guild1", "sub1", "Submitter", "auth1", "Author", "Something wild", "chan1", "msg1", "http://msg", "notes")
	if err != domain.ErrQuoteChannelNotConfigured {
		t.Fatalf("expected ErrQuoteChannelNotConfigured, got %v", err)
	}

	// Set channel
	_ = svc.SetChannelID(ctx, "guild1", "hof-chan")
	svc.SetDiscord(d)

	// Empty content error
	_, err = svc.SubmitTextQuote(ctx, "guild1", "sub1", "Submitter", "auth1", "Author", "   ", "chan1", "msg1", "http://msg", "notes")
	if err != domain.ErrQuoteContentEmpty {
		t.Fatalf("expected ErrQuoteContentEmpty, got %v", err)
	}

	// Valid quote
	q, err := svc.SubmitTextQuote(ctx, "guild1", "sub1", "Submitter", "auth1", "Author", "Why is the fridge glowing?", "chan1", "msg1", "http://msg", "at 3am")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q == nil || q.ID == "" {
		t.Fatalf("expected valid quote with ID, got %v", q)
	}
	if q.HallOfFameMessageID == "" {
		t.Fatalf("expected HallOfFameMessageID to be populated")
	}
	if len(d.sentMessages) != 1 {
		t.Fatalf("expected 1 message sent to discord, got %d", len(d.sentMessages))
	}
}

func TestQuoteService_SubmitVoiceQuote(t *testing.T) {
	repo := newFakeQuoteRepo()
	d := newFakeQuoteDiscord()
	svc := NewQuoteService(repo, nil, nil)
	ctx := context.Background()
	_ = svc.SetChannelID(ctx, "guild1", "hof-chan")
	svc.SetDiscord(d)

	// Empty content
	_, err := svc.SubmitVoiceQuote(ctx, "guild1", "sub1", "Submitter", "auth1", "Author", "   ", "")
	if err != domain.ErrQuoteContentEmpty {
		t.Fatalf("expected ErrQuoteContentEmpty, got %v", err)
	}

	// Empty author
	_, err = svc.SubmitVoiceQuote(ctx, "guild1", "sub1", "Submitter", "", "", "something said", "")
	if err != domain.ErrAuthorRequired {
		t.Fatalf("expected ErrAuthorRequired, got %v", err)
	}

	// Valid voice quote
	q, err := svc.SubmitVoiceQuote(ctx, "guild1", "sub1", "Submitter", "auth1", "Bob", "I didn't expect the microphone to be on", "in voice chat")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q.SourceType != domain.QuoteSourceVoice {
		t.Fatalf("expected source type voice, got %s", q.SourceType)
	}
}

func TestQuoteService_Vote_SelfVotePrevention(t *testing.T) {
	repo := newFakeQuoteRepo()
	d := newFakeQuoteDiscord()
	svc := NewQuoteService(repo, nil, nil)
	ctx := context.Background()
	_ = svc.SetChannelID(ctx, "guild1", "hof-chan")
	svc.SetDiscord(d)

	q, err := svc.SubmitTextQuote(ctx, "guild1", "sub1", "Submitter", "author-123", "Author", "Quoted text", "chan1", "msg1", "http://msg", "")
	if err != nil {
		t.Fatalf("submit error: %v", err)
	}

	// Self-vote attempt by author-123
	_, _, _, err = svc.Vote(ctx, q.ID, "author-123", "guild1")
	if err != domain.ErrSelfVoteNotAllowed {
		t.Fatalf("expected ErrSelfVoteNotAllowed, got %v", err)
	}

	// Another user votes
	voted, count, updatedQ, err := svc.Vote(ctx, q.ID, "voter-456", "guild1")
	if err != nil {
		t.Fatalf("vote error: %v", err)
	}
	if !voted || count != 1 || updatedQ.VoteCount != 1 {
		t.Fatalf("expected voted=true, count=1; got voted=%v, count=%d", voted, count)
	}
	if len(d.editedMsgs) != 1 {
		t.Fatalf("expected 1 discord edit, got %d", len(d.editedMsgs))
	}

	// Toggle vote off
	voted, count, _, err = svc.Vote(ctx, q.ID, "voter-456", "guild1")
	if err != nil {
		t.Fatalf("vote toggle error: %v", err)
	}
	if voted || count != 0 {
		t.Fatalf("expected voted=false, count=0; got voted=%v, count=%d", voted, count)
	}
}

func TestQuoteService_RolloverWeek_And_Init(t *testing.T) {
	repo := newFakeQuoteRepo()
	d := newFakeQuoteDiscord()
	svc := NewQuoteService(repo, nil, nil)
	ctx := context.Background()
	_ = svc.SetChannelID(ctx, "guild1", "hof-chan")
	svc.SetDiscord(d)

	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	svc.SetNow(func() time.Time { return now })
	weekStart := domain.StartOfWeek(now)

	// No quotes with votes: rollover does nothing
	top, status, err := svc.RolloverWeek(ctx, "guild1", weekStart)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if top != nil || status != "" {
		t.Fatalf("expected nil winner, got %v", top)
	}

	// Create quote and vote
	q, _ := svc.SubmitVoiceQuote(ctx, "guild1", "sub1", "Submitter", "auth1", "Alice", "This code compiles on faith alone", "")
	_, _, _, _ = svc.Vote(ctx, q.ID, "voter1", "guild1")

	// Rollover week
	winner, statusText, err := svc.RolloverWeek(ctx, "guild1", weekStart)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if winner == nil || winner.ID != q.ID {
		t.Fatalf("expected winner %s, got %v", q.ID, winner)
	}
	if !strings.Contains(statusText, "This code compiles on faith alone") {
		t.Fatalf("expected quote in status, got %s", statusText)
	}
	if !strings.Contains(statusText, "Alice") {
		t.Fatalf("expected author in status, got %s", statusText)
	}
	if d.status != statusText {
		t.Fatalf("expected discord status %q, got %q", statusText, d.status)
	}

	// Verify Init restores the custom status
	newDiscord := newFakeQuoteDiscord()
	newSvc := NewQuoteService(repo, nil, nil)
	initCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = newSvc.Init(initCtx, newDiscord, "guild1", "hof-chan")
	if err != nil {
		t.Fatalf("init error: %v", err)
	}
	if newDiscord.status != statusText {
		t.Fatalf("expected restored discord status %q, got %q", statusText, newDiscord.status)
	}
}

func TestQuoteService_FormatQuoteStatus_Length(t *testing.T) {
	longQuote := strings.Repeat("A", 200)
	author := "SuperLongAuthorName"
	status := domain.FormatQuoteStatus(longQuote, author)

	if len([]rune(status)) > 128 {
		t.Fatalf("status exceeds 128 runes: len=%d, text=%q", len([]rune(status)), status)
	}
	if !strings.HasSuffix(status, "— SuperLongAuthorName") {
		t.Fatalf("status should have author suffix, got %s", status)
	}
}
