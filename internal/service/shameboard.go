package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"syn/internal/domain"
)

// ShameBoardService manages Shame Board channel configuration, warning posts,
// shamed-user-only apologies, and moderator/admin apology removals.
type ShameBoardService struct {
	repo         domain.ShameBoardRepository
	auditRepo    domain.AuditRepository
	staffRoleIDs map[string]struct{}
	logger       *slog.Logger

	mu             sync.RWMutex
	channelByGuild map[string]string
}

// NewShameBoardService constructs a new ShameBoardService.
func NewShameBoardService(
	repo domain.ShameBoardRepository,
	auditRepo domain.AuditRepository,
	staffRoleIDs []string,
	logger *slog.Logger,
) *ShameBoardService {
	if logger == nil {
		logger = slog.Default()
	}
	roleMap := make(map[string]struct{}, len(staffRoleIDs))
	for _, r := range staffRoleIDs {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			roleMap[trimmed] = struct{}{}
		}
	}
	return &ShameBoardService{
		repo:           repo,
		auditRepo:      auditRepo,
		staffRoleIDs:   roleMap,
		logger:         logger,
		channelByGuild: make(map[string]string),
	}
}

// Init warm-loads the configured Shame Board channel from PostgreSQL (or falls back to config).
func (s *ShameBoardService) Init(ctx context.Context, guildID, fallbackChannelID string) error {
	if guildID == "" {
		return nil
	}

	resolved := strings.TrimSpace(fallbackChannelID)
	if s.repo != nil {
		cfg, err := s.repo.GetConfig(ctx, guildID)
		if err != nil {
			return fmt.Errorf("loading shame board config: %w", err)
		}
		if cfg != nil && strings.TrimSpace(cfg.ChannelID) != "" {
			resolved = strings.TrimSpace(cfg.ChannelID)
		}
	}

	if resolved != "" {
		s.mu.Lock()
		s.channelByGuild[guildID] = resolved
		s.mu.Unlock()
	}
	return nil
}

// SetChannel configures and persists the Shame Board channel for a guild.
func (s *ShameBoardService) SetChannel(ctx context.Context, guildID, channelID, actorID string) error {
	guildID = strings.TrimSpace(guildID)
	channelID = strings.TrimSpace(channelID)
	if guildID == "" || channelID == "" {
		return domain.ErrShameBoardNotConfigured
	}

	if s.repo != nil {
		if err := s.repo.SaveConfig(ctx, &domain.ShameBoardConfig{
			GuildID:   guildID,
			ChannelID: channelID,
			UpdatedAt: time.Now().UTC(),
		}); err != nil {
			return err
		}
	}

	s.mu.Lock()
	s.channelByGuild[guildID] = channelID
	s.mu.Unlock()

	s.logAudit(ctx, actorID, channelID, "SHAME_BOARD_CHANNEL_CONFIGURED")
	return nil
}

// ChannelID returns the currently configured Shame Board channel ID for the guild.
func (s *ShameBoardService) ChannelID(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.channelByGuild[guildID]
}

// IsModerator returns true if the user holds any configured staff/moderator role
// or has Discord Administrator / Manage Messages / Moderate Members permission.
func (s *ShameBoardService) IsModerator(roleIDs []string, hasDiscordModPerm bool) bool {
	if hasDiscordModPerm {
		return true
	}
	for _, r := range roleIDs {
		if _, ok := s.staffRoleIDs[r]; ok {
			return true
		}
	}
	return false
}

// CreateEntry persists a new Shame Board entry prior to posting its Discord message.
func (s *ShameBoardService) CreateEntry(ctx context.Context, entry *domain.ShameBoardEntry) error {
	if entry == nil {
		return domain.ErrShameEntryNotFound
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	if entry.WarningCount < 1 {
		entry.WarningCount = 1
	}
	if s.repo == nil {
		return domain.ErrShameBoardNotConfigured
	}
	if err := s.repo.CreateEntry(ctx, entry); err != nil {
		return err
	}
	s.logAudit(ctx, entry.AdminID, entry.UserID, fmt.Sprintf("SHAME_BOARD_POSTED:%s", entry.ID))
	return nil
}

// UpdateMessageID records the Discord message ID of a posted Shame Board entry.
func (s *ShameBoardService) UpdateMessageID(ctx context.Context, entryID, messageID string) error {
	if s.repo == nil {
		return domain.ErrShameBoardNotConfigured
	}
	return s.repo.UpdateMessageID(ctx, entryID, messageID)
}

// GetEntry retrieves a Shame Board entry by ID.
func (s *ShameBoardService) GetEntry(ctx context.Context, entryID string) (*domain.ShameBoardEntry, error) {
	if s.repo == nil {
		return nil, domain.ErrShameEntryNotFound
	}
	return s.repo.GetEntryByID(ctx, strings.TrimSpace(entryID))
}

// SubmitApology validates that ONLY the warned/shamed user is submitting the apology,
// validates content length, persists the apology, and returns the updated entry.
func (s *ShameBoardService) SubmitApology(
	ctx context.Context,
	guildID, entryID, actorID, rawApology string,
) (*domain.ShameBoardEntry, error) {
	if s.repo == nil {
		return nil, domain.ErrShameEntryNotFound
	}
	entry, err := s.repo.GetEntryByID(ctx, strings.TrimSpace(entryID))
	if err != nil {
		return nil, err
	}
	if guildID != "" && entry.GuildID != "" && entry.GuildID != guildID {
		return nil, domain.ErrShameEntryNotFound
	}
	if actorID == "" || actorID != entry.UserID {
		return nil, domain.ErrShameNotTargetUser
	}

	apology := strings.TrimSpace(rawApology)
	if apology == "" {
		return nil, domain.ErrShameApologyEmpty
	}
	if utf8.RuneCountInString(apology) > domain.MaxShameApologyLength {
		return nil, domain.ErrShameApologyTooLong
	}

	updated, err := s.repo.SetApology(ctx, entry.ID, apology, time.Now().UTC())
	if err != nil {
		return nil, err
	}

	s.logAudit(ctx, actorID, entry.ID, "SHAME_BOARD_APOLOGY_SUBMITTED")
	return updated, nil
}

// RemoveApology allows only moderators or admins to remove a non-contrite apology from a Shame Board post.
func (s *ShameBoardService) RemoveApology(
	ctx context.Context,
	guildID, entryID, moderatorID string,
	moderatorRoles []string,
	hasDiscordModPerm bool,
	rawReason string,
) (*domain.ShameBoardEntry, error) {
	if moderatorID == "" || !s.IsModerator(moderatorRoles, hasDiscordModPerm) {
		return nil, domain.ErrShameNotModerator
	}
	if s.repo == nil {
		return nil, domain.ErrShameEntryNotFound
	}

	entry, err := s.repo.GetEntryByID(ctx, strings.TrimSpace(entryID))
	if err != nil {
		return nil, err
	}
	if guildID != "" && entry.GuildID != "" && entry.GuildID != guildID {
		return nil, domain.ErrShameEntryNotFound
	}
	if strings.TrimSpace(entry.ApologyText) == "" {
		return nil, domain.ErrShameNoApologyToRemove
	}

	reason := strings.TrimSpace(rawReason)
	if reason == "" {
		reason = domain.DefaultApologyRemovalReason
	}
	if runes := []rune(reason); len(runes) > 300 {
		reason = string(runes[:300])
	}

	updated, err := s.repo.RemoveApology(ctx, entry.ID, moderatorID, reason, time.Now().UTC())
	if err != nil {
		return nil, err
	}

	s.logAudit(ctx, moderatorID, entry.UserID, fmt.Sprintf("SHAME_BOARD_APOLOGY_REMOVED:%s:%s", entry.ID, reason))
	return updated, nil
}

// GetStats returns Shame Board post & apology counters for a guild.
func (s *ShameBoardService) GetStats(ctx context.Context, guildID string) (*domain.ShameBoardStats, error) {
	if s.repo == nil {
		return &domain.ShameBoardStats{}, nil
	}
	return s.repo.GetStats(ctx, guildID)
}

func (s *ShameBoardService) logAudit(ctx context.Context, actorID, targetID, action string) {
	if s.auditRepo == nil || actorID == "" {
		return
	}
	if err := s.auditRepo.LogAudit(ctx, actorID, targetID, action); err != nil {
		s.logger.Warn("failed to record shame board audit log", "action", action, "error", err)
	}
}
