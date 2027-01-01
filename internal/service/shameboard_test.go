package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"syn/internal/domain"
)

type mockShameBoardRepo struct {
	mu      sync.Mutex
	configs map[string]*domain.ShameBoardConfig
	entries map[string]*domain.ShameBoardEntry
	nextID  int
}

func newMockShameBoardRepo() *mockShameBoardRepo {
	return &mockShameBoardRepo{
		configs: make(map[string]*domain.ShameBoardConfig),
		entries: make(map[string]*domain.ShameBoardEntry),
	}
}

func (m *mockShameBoardRepo) GetConfig(_ context.Context, guildID string) (*domain.ShameBoardConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.configs[guildID]; ok {
		cp := *c
		return &cp, nil
	}
	return nil, nil
}

func (m *mockShameBoardRepo) SaveConfig(_ context.Context, cfg *domain.ShameBoardConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *cfg
	m.configs[cfg.GuildID] = &cp
	return nil
}

func (m *mockShameBoardRepo) CreateEntry(_ context.Context, entry *domain.ShameBoardEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	if entry.ID == "" {
		entry.ID = "entry-" + strings.Repeat("0", 4) + string(rune('0'+m.nextID))
	}
	cp := *entry
	m.entries[entry.ID] = &cp
	return nil
}

func (m *mockShameBoardRepo) UpdateMessageID(_ context.Context, entryID, messageID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return domain.ErrShameEntryNotFound
	}
	e.MessageID = messageID
	return nil
}

func (m *mockShameBoardRepo) GetEntryByID(_ context.Context, entryID string) (*domain.ShameBoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return nil, domain.ErrShameEntryNotFound
	}
	cp := *e
	return &cp, nil
}

func (m *mockShameBoardRepo) SetApology(_ context.Context, entryID, apologyText string, at time.Time) (*domain.ShameBoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return nil, domain.ErrShameEntryNotFound
	}
	t := at
	e.ApologyText = apologyText
	e.ApologyAt = &t
	e.ApologyRemovedBy = ""
	e.ApologyRemovedReason = ""
	e.ApologyRemovedAt = nil
	cp := *e
	return &cp, nil
}

func (m *mockShameBoardRepo) RemoveApology(_ context.Context, entryID, moderatorID, reason string, at time.Time) (*domain.ShameBoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return nil, domain.ErrShameEntryNotFound
	}
	t := at
	e.ApologyText = ""
	e.ApologyAt = nil
	e.ApologyRemovedBy = moderatorID
	e.ApologyRemovedReason = reason
	e.ApologyRemovedAt = &t
	cp := *e
	return &cp, nil
}

func (m *mockShameBoardRepo) GetStats(_ context.Context, guildID string) (*domain.ShameBoardStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stats := &domain.ShameBoardStats{}
	for _, e := range m.entries {
		if e.GuildID != guildID {
			continue
		}
		stats.TotalEntries++
		if e.ApologyText != "" {
			stats.ActiveApologies++
		}
		if e.ApologyRemovedBy != "" {
			stats.RemovedApologies++
		}
	}
	return stats, nil
}

type mockShameAuditRepo struct {
	mu      sync.Mutex
	actions []string
}

func (m *mockShameAuditRepo) LogAudit(_ context.Context, actorID, targetID, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.actions = append(m.actions, actorID+"->"+targetID+":"+action)
	return nil
}

func TestShameBoardService_ConfigAndChannelLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockShameBoardRepo()
	audit := &mockShameAuditRepo{}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	svc := NewShameBoardService(repo, audit, []string{"role_staff"}, logger)

	if err := svc.Init(ctx, "guild_1", "chan_fallback"); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if got := svc.ChannelID("guild_1"); got != "chan_fallback" {
		t.Fatalf("expected fallback channel, got %q", got)
	}

	if err := svc.SetChannel(ctx, "guild_1", "chan_db", "mod_1"); err != nil {
		t.Fatalf("SetChannel failed: %v", err)
	}
	if got := svc.ChannelID("guild_1"); got != "chan_db" {
		t.Fatalf("expected updated channel chan_db, got %q", got)
	}

	// New service instance should load persisted DB channel instead of fallback.
	svc2 := NewShameBoardService(repo, audit, []string{"role_staff"}, logger)
	if err := svc2.Init(ctx, "guild_1", "chan_fallback"); err != nil {
		t.Fatalf("second Init failed: %v", err)
	}
	if got := svc2.ChannelID("guild_1"); got != "chan_db" {
		t.Fatalf("expected persisted chan_db, got %q", got)
	}
}

func TestShameBoardService_ApologyAndModeratorRemoval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockShameBoardRepo()
	audit := &mockShameAuditRepo{}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	svc := NewShameBoardService(repo, audit, []string{"role_staff"}, logger)

	entry := &domain.ShameBoardEntry{
		GuildID:      "guild_1",
		ChannelID:    "chan_shame",
		UserID:       "user_shamed",
		AdminID:      "mod_issuer",
		Reason:       "Disrespectful behavior in general",
		RuleMatched:  "Rule 1: Respect",
		WarningCount: 2,
	}
	if err := svc.CreateEntry(ctx, entry); err != nil {
		t.Fatalf("CreateEntry failed: %v", err)
	}

	// Bystander cannot submit apology
	if _, err := svc.SubmitApology(ctx, "guild_1", entry.ID, "user_other", "Sorry!"); !errors.Is(err, domain.ErrShameNotTargetUser) {
		t.Fatalf("expected ErrShameNotTargetUser for bystander, got %v", err)
	}
	// Even the issuing mod cannot submit an apology on behalf of the shamed user
	if _, err := svc.SubmitApology(ctx, "guild_1", entry.ID, "mod_issuer", "Sorry!"); !errors.Is(err, domain.ErrShameNotTargetUser) {
		t.Fatalf("expected ErrShameNotTargetUser for mod, got %v", err)
	}
	// Empty apology rejected
	if _, err := svc.SubmitApology(ctx, "guild_1", entry.ID, "user_shamed", "   "); !errors.Is(err, domain.ErrShameApologyEmpty) {
		t.Fatalf("expected ErrShameApologyEmpty, got %v", err)
	}
	// Overlong apology rejected
	if _, err := svc.SubmitApology(ctx, "guild_1", entry.ID, "user_shamed", strings.Repeat("a", domain.MaxShameApologyLength+1)); !errors.Is(err, domain.ErrShameApologyTooLong) {
		t.Fatalf("expected ErrShameApologyTooLong, got %v", err)
	}
	// Cannot remove apology when none exists yet
	if _, err := svc.RemoveApology(ctx, "guild_1", entry.ID, "mod_1", []string{"role_staff"}, false, ""); !errors.Is(err, domain.ErrShameNoApologyToRemove) {
		t.Fatalf("expected ErrShameNoApologyToRemove, got %v", err)
	}

	// Shamed user submits apology
	updated, err := svc.SubmitApology(ctx, "guild_1", entry.ID, "user_shamed", "lol whatever sorry i guess")
	if err != nil {
		t.Fatalf("SubmitApology failed: %v", err)
	}
	if updated.ApologyText != "lol whatever sorry i guess" || updated.ApologyAt == nil {
		t.Fatalf("unexpected apology state: %+v", updated)
	}

	// Non-moderator (and shamed user) cannot remove apology
	if _, err := svc.RemoveApology(ctx, "guild_1", entry.ID, "user_shamed", nil, false, "regret"); !errors.Is(err, domain.ErrShameNotModerator) {
		t.Fatalf("expected ErrShameNotModerator for shamed user, got %v", err)
	}
	if _, err := svc.RemoveApology(ctx, "guild_1", entry.ID, "user_other", []string{"role_member"}, false, "bad"); !errors.Is(err, domain.ErrShameNotModerator) {
		t.Fatalf("expected ErrShameNotModerator for regular member, got %v", err)
	}

	// Staff moderator removes non-contrite apology with blank reason -> defaults to DefaultApologyRemovalReason
	removed, err := svc.RemoveApology(ctx, "guild_1", entry.ID, "mod_2", []string{"role_staff"}, false, "   ")
	if err != nil {
		t.Fatalf("RemoveApology failed for staff role: %v", err)
	}
	if removed.ApologyText != "" || removed.ApologyAt != nil {
		t.Fatalf("expected apology to be cleared, got %+v", removed)
	}
	if removed.ApologyRemovedBy != "mod_2" || removed.ApologyRemovedReason != domain.DefaultApologyRemovalReason {
		t.Fatalf("unexpected removal metadata: by=%q reason=%q", removed.ApologyRemovedBy, removed.ApologyRemovedReason)
	}

	// Shamed user submits a sincere second apology -> clears prior removal notice
	resubmitted, err := svc.SubmitApology(ctx, "guild_1", entry.ID, "user_shamed", "I genuinely apologize for my behavior and will follow the rules.")
	if err != nil {
		t.Fatalf("second SubmitApology failed: %v", err)
	}
	if resubmitted.ApologyRemovedBy != "" || resubmitted.ApologyRemovedReason != "" {
		t.Fatalf("expected prior removal notice to be cleared, got %+v", resubmitted)
	}

	// Discord Admin (without configured staff role) can also remove an apology with custom reason
	removed2, err := svc.RemoveApology(ctx, "guild_1", entry.ID, "admin_1", nil, true, "Still dismissive of staff")
	if err != nil {
		t.Fatalf("RemoveApology failed for Discord admin perm: %v", err)
	}
	if removed2.ApologyRemovedBy != "admin_1" || removed2.ApologyRemovedReason != "Still dismissive of staff" {
		t.Fatalf("unexpected admin removal metadata: %+v", removed2)
	}

	stats, err := svc.GetStats(ctx, "guild_1")
	if err != nil {
		t.Fatalf("GetStats failed: %v", err)
	}
	if stats.TotalEntries != 1 || stats.ActiveApologies != 0 || stats.RemovedApologies != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}
