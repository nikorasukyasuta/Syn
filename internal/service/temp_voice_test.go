package service

import (
	"context"
	"sync"
	"testing"

	"syn/internal/domain"
)

type fakeTempVoiceRepo struct {
	mu       sync.Mutex
	channels map[string]*domain.TempVoiceChannel
	bans     map[string]struct{}
}

func newFakeTempVoiceRepo() *fakeTempVoiceRepo {
	return &fakeTempVoiceRepo{channels: map[string]*domain.TempVoiceChannel{}, bans: map[string]struct{}{}}
}

func (r *fakeTempVoiceRepo) CreateChannel(_ context.Context, ch *domain.TempVoiceChannel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *ch
	r.channels[ch.ChannelID] = &cp
	return nil
}

func (r *fakeTempVoiceRepo) ListChannels(_ context.Context, _ string) ([]*domain.TempVoiceChannel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.TempVoiceChannel
	for _, ch := range r.channels {
		cp := *ch
		out = append(out, &cp)
	}
	return out, nil
}

func (r *fakeTempVoiceRepo) SetOwner(_ context.Context, channelID, ownerID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		ch.OwnerID = ownerID
	}
	return nil
}

func (r *fakeTempVoiceRepo) SetLocked(_ context.Context, channelID string, locked bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		ch.Locked = locked
	}
	return nil
}

func (r *fakeTempVoiceRepo) DeleteChannel(_ context.Context, channelID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.channels, channelID)
	return nil
}

func (r *fakeTempVoiceRepo) ListBans(_ context.Context, _ string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for id := range r.bans {
		out = append(out, id)
	}
	return out, nil
}

func (r *fakeTempVoiceRepo) CreateBan(_ context.Context, _, userID, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bans[userID] = struct{}{}
	return nil
}

func (r *fakeTempVoiceRepo) DeleteBan(_ context.Context, _, userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.bans, userID)
	return nil
}

func TestTempVoiceService_LevelGate(t *testing.T) {
	svc := NewTempVoiceService(newFakeTempVoiceRepo(), []string{"lvl2", " lvl5 ", ""}, nil)
	if !svc.LevelGateConfigured() {
		t.Fatal("expected level gate to be configured")
	}
	if !svc.HasLevelAccess([]string{"other", "lvl5"}) {
		t.Error("expected Level 5 role to unlock access")
	}
	if svc.HasLevelAccess([]string{"unverified", "level1"}) {
		t.Error("expected non Level 2+ roles to be denied")
	}

	unconfigured := NewTempVoiceService(newFakeTempVoiceRepo(), nil, nil)
	if unconfigured.HasLevelAccess([]string{"lvl2"}) {
		t.Error("expected access to be denied when no level roles are configured")
	}
}

func TestTempVoiceService_Lifecycle(t *testing.T) {
	ctx := context.Background()
	repo := newFakeTempVoiceRepo()
	svc := NewTempVoiceService(repo, []string{"lvl2"}, nil)

	if err := svc.Track(ctx, "vc1", "g1", "u1"); err != nil {
		t.Fatalf("Track: %v", err)
	}
	if ch, ok := svc.GetByOwner("g1", "u1"); !ok || ch.ChannelID != "vc1" {
		t.Fatalf("expected u1 to own vc1, got %+v ok=%v", ch, ok)
	}

	if err := svc.SetLocked(ctx, "vc1", true); err != nil {
		t.Fatalf("SetLocked: %v", err)
	}
	if err := svc.SetOwner(ctx, "vc1", "u2"); err != nil {
		t.Fatalf("SetOwner: %v", err)
	}
	ch, _ := svc.Get("vc1")
	if ch.OwnerID != "u2" || !ch.Locked {
		t.Errorf("unexpected channel state: %+v", ch)
	}
	if _, ok := svc.GetByOwner("g1", "u1"); ok {
		t.Error("u1 should no longer own a channel after transfer")
	}

	if err := svc.SetOwner(ctx, "missing", "u3"); err != domain.ErrTempVoiceNotFound {
		t.Errorf("expected ErrTempVoiceNotFound, got %v", err)
	}

	if err := svc.Remove(ctx, "vc1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, ok := svc.Get("vc1"); ok {
		t.Error("expected vc1 to be removed")
	}
}

func TestTempVoiceService_BanAndLoad(t *testing.T) {
	ctx := context.Background()
	repo := newFakeTempVoiceRepo()
	svc := NewTempVoiceService(repo, []string{"lvl2"}, nil)

	if err := svc.Ban(ctx, "g1", "u9", "owner"); err != nil {
		t.Fatalf("Ban: %v", err)
	}
	if !svc.IsBanned("u9") {
		t.Error("expected u9 to be banned")
	}

	_ = svc.Track(ctx, "vc1", "g1", "u1")
	reloaded := NewTempVoiceService(repo, []string{"lvl2"}, nil)
	chans, err := reloaded.Load(ctx, "g1")
	if err != nil || len(chans) != 1 {
		t.Fatalf("Load: chans=%d err=%v", len(chans), err)
	}
	if !reloaded.IsBanned("u9") {
		t.Error("expected ban to persist across reload")
	}

	if err := svc.Unban(ctx, "g1", "u9"); err != nil {
		t.Fatalf("Unban: %v", err)
	}
	if svc.IsBanned("u9") {
		t.Error("expected u9 to be unbanned")
	}
}
