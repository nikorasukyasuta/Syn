package quote_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/quote"
	"syn/internal/domain"
	"syn/internal/service"
)

type mockQuoteRepo struct {
	mu     sync.Mutex
	config *domain.QuoteConfig
	quotes map[string]*domain.Quote
	votes  map[string]map[string]bool
	nextID int
}

func newMockQuoteRepo() *mockQuoteRepo {
	return &mockQuoteRepo{
		quotes: make(map[string]*domain.Quote),
		votes:  make(map[string]map[string]bool),
		nextID: 1,
	}
}

func (r *mockQuoteRepo) SaveConfig(_ context.Context, cfg *domain.QuoteConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cfg
	r.config = &cp
	return nil
}

func (r *mockQuoteRepo) GetConfig(_ context.Context, _ string) (*domain.QuoteConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.config == nil {
		return nil, nil
	}
	cp := *r.config
	return &cp, nil
}

func (r *mockQuoteRepo) CreateQuote(_ context.Context, q *domain.Quote) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q.ID == "" {
		q.ID = fmt.Sprintf("quote_%d", r.nextID)
		r.nextID++
	}
	cp := *q
	r.quotes[q.ID] = &cp
	return nil
}

func (r *mockQuoteRepo) GetQuote(_ context.Context, id string) (*domain.Quote, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q, ok := r.quotes[id]
	if !ok {
		return nil, domain.ErrQuoteNotFound
	}
	cp := *q
	return &cp, nil
}

func (r *mockQuoteRepo) GetQuoteByMessageID(_ context.Context, messageID string) (*domain.Quote, error) {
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

func (r *mockQuoteRepo) UpdateHallOfFameMessageID(_ context.Context, id, messageID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q, ok := r.quotes[id]; ok {
		q.HallOfFameMessageID = messageID
	}
	return nil
}

func (r *mockQuoteRepo) ToggleVote(_ context.Context, quoteID, userID, _ string) (bool, int, error) {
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

func (r *mockQuoteRepo) HasVoted(_ context.Context, quoteID, userID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	userVotes, ok := r.votes[quoteID]
	if !ok {
		return false, nil
	}
	return userVotes[userID], nil
}

func (r *mockQuoteRepo) GetWeeklyLeaderboard(_ context.Context, _ string, _ time.Time, _ int) ([]*domain.Quote, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []*domain.Quote
	for _, q := range r.quotes {
		cp := *q
		list = append(list, &cp)
	}
	return list, nil
}

func (r *mockQuoteRepo) GetTopQuoteForWeek(_ context.Context, _ string, _ time.Time) (*domain.Quote, error) {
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

func (r *mockQuoteRepo) MarkWinner(_ context.Context, guildID, quoteID, statusText string) error {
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

func (r *mockQuoteRepo) DeleteQuote(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.quotes, id)
	delete(r.votes, id)
	return nil
}

func newMockDiscordSessionWithHandler(handler func(req *http.Request) (*http.Response, error)) *discordgo.Session {
	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(handler)
	return s
}

func TestQuoteCommandDefinitions(t *testing.T) {
	// Message Context Menu
	msgCmd := quote.QuoteMessageCommandDefinition()
	if msgCmd.Name != "Quote to Hall of Fame" {
		t.Fatalf("expected context menu name 'Quote to Hall of Fame', got %s", msgCmd.Name)
	}
	if msgCmd.Type != discordgo.MessageApplicationCommand {
		t.Fatalf("expected MessageApplicationCommand type, got %v", msgCmd.Type)
	}
	if msgCmd.Description != "" {
		t.Fatalf("expected empty description for MessageApplicationCommand, got %q", msgCmd.Description)
	}

	// Slash Command
	slashCmd := quote.QuoteCommandDefinition()
	if slashCmd.Name != "quote" {
		t.Fatalf("expected slash command name 'quote', got %s", slashCmd.Name)
	}
	expectedSubcommands := map[string]bool{
		"voice":       false,
		"message":     false,
		"leaderboard": false,
		"status":      false,
		"setup":       false,
		"rollover":    false,
		"set-winner":  false,
	}
	for _, opt := range slashCmd.Options {
		if _, ok := expectedSubcommands[opt.Name]; ok {
			expectedSubcommands[opt.Name] = true
		}
	}
	for sub, found := range expectedSubcommands {
		if !found {
			t.Errorf("missing expected subcommand %q in /quote", sub)
		}
	}
}

func TestQuoteHandler_HandleVoiceAndVoting(t *testing.T) {
	repo := newMockQuoteRepo()
	quoteSvc := service.NewQuoteService(repo, nil, nil)
	_ = quoteSvc.SetChannelID(context.Background(), "guild_1", "chan_hof")

	cfg := &config.Config{
		GuildID:      "guild_1",
		StaffRoleIDs: []string{"role_staff"},
	}

	session := newMockDiscordSessionWithHandler(func(req *http.Request) (*http.Response, error) {
		body := `{}`
		if strings.Contains(req.URL.Path, "/messages") {
			body = `{"id": "msg_hof_1"}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})
	quoteSvc.SetDiscord(session)

	h := quote.NewQuoteHandler(quoteSvc, cfg, nil, nil)

	// Voice quote submission
	voiceInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_voice_1",
			Token:   "tok_voice_1",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "submitter_1", Username: "SubmitterUser"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "quote",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "voice",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "speaker",
								Type:  discordgo.ApplicationCommandOptionUser,
								Value: "speaker_123",
							},
							{
								Name:  "quote",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "I didn't think the microwave would explode",
							},
							{
								Name:  "context",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "cooking at 4 AM",
							},
						},
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"speaker_123": {ID: "speaker_123", Username: "SpeakerBob"},
					},
				},
			},
		},
	}

	h.HandleQuoteCommand(session, voiceInteraction)

	// Verify quote created in repo
	if len(repo.quotes) != 1 {
		t.Fatalf("expected 1 quote in repo, got %d", len(repo.quotes))
	}
	var createdQ *domain.Quote
	for _, q := range repo.quotes {
		createdQ = q
	}
	if createdQ.AuthorID != "speaker_123" {
		t.Errorf("expected author speaker_123, got %s", createdQ.AuthorID)
	}
	if createdQ.SourceType != domain.QuoteSourceVoice {
		t.Errorf("expected source type voice, got %s", createdQ.SourceType)
	}

	// Button vote click: Self-voting attempt
	selfVoteInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_vote_self",
			Token:   "tok_vote_self",
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "speaker_123"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_quote_vote:" + createdQ.ID,
			},
		},
	}
	handled := h.HandleComponentInteraction(session, selfVoteInteraction)
	if !handled {
		t.Fatal("expected component interaction to be handled")
	}

	// Another user votes
	validVoteInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_vote_valid",
			Token:   "tok_vote_valid",
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "fan_456"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_quote_vote:" + createdQ.ID,
			},
		},
	}
	handled = h.HandleComponentInteraction(session, validVoteInteraction)
	if !handled {
		t.Fatal("expected component interaction to be handled")
	}

	updatedQ, _ := repo.GetQuote(context.Background(), createdQ.ID)
	if updatedQ.VoteCount != 1 {
		t.Errorf("expected 1 vote, got %d", updatedQ.VoteCount)
	}
}

func TestQuoteHandler_HandleMessageAndContextMenu(t *testing.T) {
	repo := newMockQuoteRepo()
	quoteSvc := service.NewQuoteService(repo, nil, nil)
	_ = quoteSvc.SetChannelID(context.Background(), "guild_1", "chan_hof")

	cfg := &config.Config{
		GuildID:      "guild_1",
		StaffRoleIDs: []string{"role_staff"},
	}

	session := newMockDiscordSessionWithHandler(func(req *http.Request) (*http.Response, error) {
		body := `{}`
		if strings.Contains(req.URL.Path, "/messages/msg_target_999") {
			body = `{"id": "msg_target_999", "channel_id": "chan_general", "content": "Pineapple belongs on cereal", "author": {"id": "author_777", "username": "CerealLover"}}`
		} else if strings.Contains(req.URL.Path, "/messages") {
			body = `{"id": "msg_hof_2"}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})
	quoteSvc.SetDiscord(session)
	h := quote.NewQuoteHandler(quoteSvc, cfg, nil, nil)

	// Slash command: /quote message link:https://discord.com/channels/guild_1/chan_general/msg_target_999
	msgInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_msg_slash",
			Token:   "tok_msg_slash",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "submitter_99", Username: "Submitter99"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "quote",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "message",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "link",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "https://discord.com/channels/guild_1/chan_general/msg_target_999",
							},
						},
					},
				},
			},
		},
	}
	h.HandleQuoteCommand(session, msgInteraction)

	// Context Menu command: Right-click -> Apps -> "Quote to Hall of Fame"
	contextMenuInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_ctx_menu",
			Token:   "tok_ctx_menu",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "submitter_100", Username: "Submitter100"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name:     "Quote to Hall of Fame",
				TargetID: "msg_target_999",
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Messages: map[string]*discordgo.Message{
						"msg_target_999": {
							ID:        "msg_target_999",
							ChannelID: "chan_general",
							Content:   "Pineapple belongs on cereal",
							Author: &discordgo.User{
								ID:       "author_777",
								Username: "CerealLover",
							},
						},
					},
				},
			},
		},
	}
	h.HandleQuoteMessageContextMenu(session, contextMenuInteraction)

	if len(repo.quotes) < 1 {
		t.Fatalf("expected quotes created in repo, got %d", len(repo.quotes))
	}
}

func TestQuoteHandler_StaffGating(t *testing.T) {
	repo := newMockQuoteRepo()
	quoteSvc := service.NewQuoteService(repo, nil, nil)
	cfg := &config.Config{
		GuildID:      "guild_1",
		StaffRoleIDs: []string{"role_staff"},
	}

	session := common.NewMockSessionWithResponse(http.StatusOK, `{}`)
	h := quote.NewQuoteHandler(quoteSvc, cfg, nil, nil)

	// Non-staff running /quote rollover
	nonStaffInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_rollover_nonstaff",
			Token:   "tok_rollover_nonstaff",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				Roles: []string{"regular_member"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "quote",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "rollover",
						Type: discordgo.ApplicationCommandOptionSubCommand,
					},
				},
			},
		},
	}
	h.HandleQuoteCommand(session, nonStaffInteraction)

	// Staff running /quote rollover
	staffInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_rollover_staff",
			Token:   "tok_rollover_staff",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "quote",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "rollover",
						Type: discordgo.ApplicationCommandOptionSubCommand,
					},
				},
			},
		},
	}
	h.HandleQuoteCommand(session, staffInteraction)
}

