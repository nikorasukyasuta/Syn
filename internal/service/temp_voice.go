package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"syn/internal/domain"
)

// TempVoiceService manages temporary voice channel ownership, lock state, level gating and creation bans.
// State is cached in memory and written through to the repository.
type TempVoiceService struct {
	repo         domain.TempVoiceRepository
	levelRoleIDs map[string]struct{}
	logger       *slog.Logger

	mu       sync.RWMutex
	channels map[string]*domain.TempVoiceChannel
	bans     map[string]struct{}
}

// NewTempVoiceService constructs a TempVoiceService; levelRoleIDs are the Level 4 (Inner Circle) roles that unlock creation.
func NewTempVoiceService(repo domain.TempVoiceRepository, levelRoleIDs []string, logger *slog.Logger) *TempVoiceService {
	if logger == nil {
		logger = slog.Default()
	}
	levels := make(map[string]struct{}, len(levelRoleIDs))
	for _, id := range levelRoleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			levels[trimmed] = struct{}{}
		}
	}
	return &TempVoiceService{
		repo:         repo,
		levelRoleIDs: levels,
		logger:       logger,
		channels:     make(map[string]*domain.TempVoiceChannel),
		bans:         make(map[string]struct{}),
	}
}

// AddLevelRoleIDs registers additional role IDs (such as a dynamically resolved Level 4 role) that unlock temporary voice channels.
func (s *TempVoiceService) AddLevelRoleIDs(roleIDs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.levelRoleIDs == nil {
		s.levelRoleIDs = make(map[string]struct{})
	}
	for _, id := range roleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			s.levelRoleIDs[trimmed] = struct{}{}
		}
	}
}

// LevelGateConfigured reports whether any Level 4 (or configured level gate) role is configured.
func (s *TempVoiceService) LevelGateConfigured() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.levelRoleIDs) > 0
}

// HasLevelAccess reports whether the given roles include a Level 4 (or configured level gate) role.
func (s *TempVoiceService) HasLevelAccess(roleIDs []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, id := range roleIDs {
		if _, ok := s.levelRoleIDs[id]; ok {
			return true
		}
	}
	return false
}

// Load warms the in-memory cache from the repository and returns the tracked channels.
func (s *TempVoiceService) Load(ctx context.Context, guildID string) ([]*domain.TempVoiceChannel, error) {
	chans, err := s.repo.ListChannels(ctx, guildID)
	if err != nil {
		return nil, err
	}
	bans, err := s.repo.ListBans(ctx, guildID)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels = make(map[string]*domain.TempVoiceChannel, len(chans))
	for _, ch := range chans {
		s.channels[ch.ChannelID] = ch
	}
	s.bans = make(map[string]struct{}, len(bans))
	for _, id := range bans {
		s.bans[id] = struct{}{}
	}
	return chans, nil
}

// List returns copies of all tracked channels.
func (s *TempVoiceService) List() []*domain.TempVoiceChannel {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.TempVoiceChannel, 0, len(s.channels))
	for _, ch := range s.channels {
		cp := *ch
		out = append(out, &cp)
	}
	return out
}

// Get returns a copy of the tracked channel, if any.
func (s *TempVoiceService) Get(channelID string) (*domain.TempVoiceChannel, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ch, ok := s.channels[channelID]
	if !ok {
		return nil, false
	}
	cp := *ch
	return &cp, true
}

// GetByOwner returns a channel currently owned by the user, if any.
func (s *TempVoiceService) GetByOwner(guildID, userID string) (*domain.TempVoiceChannel, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ch := range s.channels {
		if ch.GuildID == guildID && ch.OwnerID == userID {
			cp := *ch
			return &cp, true
		}
	}
	return nil, false
}

// Track registers a newly created temporary channel.
func (s *TempVoiceService) Track(ctx context.Context, channelID, guildID, ownerID string) error {
	ch := &domain.TempVoiceChannel{ChannelID: channelID, GuildID: guildID, OwnerID: ownerID, CreatedAt: time.Now().UTC()}
	if err := s.repo.CreateChannel(ctx, ch); err != nil {
		return err
	}
	s.mu.Lock()
	s.channels[channelID] = ch
	s.mu.Unlock()
	return nil
}

// SetOwner transfers ownership of a tracked channel.
func (s *TempVoiceService) SetOwner(ctx context.Context, channelID, ownerID string) error {
	if _, ok := s.Get(channelID); !ok {
		return domain.ErrTempVoiceNotFound
	}
	if err := s.repo.SetOwner(ctx, channelID, ownerID); err != nil {
		return err
	}
	s.mu.Lock()
	if ch, ok := s.channels[channelID]; ok {
		ch.OwnerID = ownerID
	}
	s.mu.Unlock()
	return nil
}

// SetLocked records the lock state of a tracked channel.
func (s *TempVoiceService) SetLocked(ctx context.Context, channelID string, locked bool) error {
	if _, ok := s.Get(channelID); !ok {
		return domain.ErrTempVoiceNotFound
	}
	if err := s.repo.SetLocked(ctx, channelID, locked); err != nil {
		return err
	}
	s.mu.Lock()
	if ch, ok := s.channels[channelID]; ok {
		ch.Locked = locked
	}
	s.mu.Unlock()
	return nil
}

// Remove stops tracking a channel (after it was deleted).
func (s *TempVoiceService) Remove(ctx context.Context, channelID string) error {
	if err := s.repo.DeleteChannel(ctx, channelID); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.channels, channelID)
	s.mu.Unlock()
	return nil
}

// IsBanned reports whether the user may not create or manage temporary voice channels.
func (s *TempVoiceService) IsBanned(userID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.bans[userID]
	return ok
}

// Ban bars a user from creating or managing temporary voice channels.
func (s *TempVoiceService) Ban(ctx context.Context, guildID, userID, bannedBy string) error {
	if err := s.repo.CreateBan(ctx, guildID, userID, bannedBy); err != nil {
		return fmt.Errorf("banning user from temp voice: %w", err)
	}
	s.mu.Lock()
	s.bans[userID] = struct{}{}
	s.mu.Unlock()
	return nil
}

// Unban restores a user's ability to create temporary voice channels.
func (s *TempVoiceService) Unban(ctx context.Context, guildID, userID string) error {
	if err := s.repo.DeleteBan(ctx, guildID, userID); err != nil {
		return fmt.Errorf("unbanning user from temp voice: %w", err)
	}
	s.mu.Lock()
	delete(s.bans, userID)
	s.mu.Unlock()
	return nil
}
