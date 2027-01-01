package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"syn/internal/domain"
)

// ShameBoardRepo implements domain.ShameBoardRepository using PostgreSQL.
type ShameBoardRepo struct {
	pool *pgxpool.Pool
}

// NewShameBoardRepo constructs a new ShameBoardRepo.
func NewShameBoardRepo(pool *pgxpool.Pool) *ShameBoardRepo {
	return &ShameBoardRepo{pool: pool}
}

// GetConfig retrieves the persisted Shame Board channel config for a guild.
func (r *ShameBoardRepo) GetConfig(ctx context.Context, guildID string) (*domain.ShameBoardConfig, error) {
	const query = `
		SELECT guild_id, channel_id, updated_at
		FROM shame_board_config
		WHERE guild_id = $1
	`
	cfg := &domain.ShameBoardConfig{}
	err := r.pool.QueryRow(ctx, query, guildID).Scan(&cfg.GuildID, &cfg.ChannelID, &cfg.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying shame board config: %w", err)
	}
	return cfg, nil
}

// SaveConfig upserts the Shame Board channel configuration for a guild.
func (r *ShameBoardRepo) SaveConfig(ctx context.Context, cfg *domain.ShameBoardConfig) error {
	const query = `
		INSERT INTO shame_board_config (guild_id, channel_id, updated_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (guild_id)
		DO UPDATE SET channel_id = EXCLUDED.channel_id, updated_at = EXCLUDED.updated_at
		RETURNING updated_at
	`
	if cfg.UpdatedAt.IsZero() {
		cfg.UpdatedAt = time.Now().UTC()
	}
	if err := r.pool.QueryRow(ctx, query, cfg.GuildID, cfg.ChannelID, cfg.UpdatedAt).Scan(&cfg.UpdatedAt); err != nil {
		return fmt.Errorf("saving shame board config: %w", err)
	}
	return nil
}

// CreateEntry inserts a new Shame Board entry and populates its generated ID and timestamp.
func (r *ShameBoardRepo) CreateEntry(ctx context.Context, entry *domain.ShameBoardEntry) error {
	const query = `
		INSERT INTO shame_board_entries (
			guild_id, warning_id, channel_id, message_id, user_id, admin_id,
			reason, rule_matched, message_snippet, warning_count, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11
		)
		RETURNING id::text, created_at
	`
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	if entry.WarningCount < 1 {
		entry.WarningCount = 1
	}

	err := r.pool.QueryRow(
		ctx,
		query,
		entry.GuildID,
		entry.WarningID,
		entry.ChannelID,
		entry.MessageID,
		entry.UserID,
		entry.AdminID,
		entry.Reason,
		entry.RuleMatched,
		entry.MessageSnippet,
		entry.WarningCount,
		entry.CreatedAt,
	).Scan(&entry.ID, &entry.CreatedAt)
	if err != nil {
		return fmt.Errorf("creating shame board entry: %w", err)
	}
	return nil
}

// UpdateMessageID records the Discord message ID posted to the Shame Board channel.
func (r *ShameBoardRepo) UpdateMessageID(ctx context.Context, entryID, messageID string) error {
	const query = `
		UPDATE shame_board_entries
		SET message_id = $2
		WHERE id = $1::uuid
	`
	tag, err := r.pool.Exec(ctx, query, entryID, messageID)
	if err != nil {
		if isInvalidUUIDError(err) {
			return domain.ErrShameEntryNotFound
		}
		return fmt.Errorf("updating shame board message_id: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrShameEntryNotFound
	}
	return nil
}

// GetEntryByID loads a Shame Board entry by its UUID string.
func (r *ShameBoardRepo) GetEntryByID(ctx context.Context, entryID string) (*domain.ShameBoardEntry, error) {
	const query = `
		SELECT id::text, guild_id, warning_id, channel_id, message_id,
		       user_id, admin_id, reason, rule_matched, message_snippet,
		       warning_count, apology_text, apology_at,
		       apology_removed_by, apology_removed_reason, apology_removed_at,
		       created_at
		FROM shame_board_entries
		WHERE id = $1::uuid
	`
	entry, err := scanShameBoardEntry(r.pool.QueryRow(ctx, query, entryID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUIDError(err) {
			return nil, domain.ErrShameEntryNotFound
		}
		return nil, fmt.Errorf("querying shame board entry: %w", err)
	}
	return entry, nil
}

// SetApology records or updates the shamed member's apology and clears any prior removal notice.
func (r *ShameBoardRepo) SetApology(ctx context.Context, entryID, apologyText string, at time.Time) (*domain.ShameBoardEntry, error) {
	const query = `
		UPDATE shame_board_entries
		SET apology_text = $2,
		    apology_at = $3,
		    apology_removed_by = '',
		    apology_removed_reason = '',
		    apology_removed_at = NULL
		WHERE id = $1::uuid
		RETURNING id::text, guild_id, warning_id, channel_id, message_id,
		          user_id, admin_id, reason, rule_matched, message_snippet,
		          warning_count, apology_text, apology_at,
		          apology_removed_by, apology_removed_reason, apology_removed_at,
		          created_at
	`
	entry, err := scanShameBoardEntry(r.pool.QueryRow(ctx, query, entryID, apologyText, at))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUIDError(err) {
			return nil, domain.ErrShameEntryNotFound
		}
		return nil, fmt.Errorf("saving shame board apology: %w", err)
	}
	return entry, nil
}

// RemoveApology clears the active apology and records which moderator removed it and why.
func (r *ShameBoardRepo) RemoveApology(ctx context.Context, entryID, moderatorID, reason string, at time.Time) (*domain.ShameBoardEntry, error) {
	const query = `
		UPDATE shame_board_entries
		SET apology_text = '',
		    apology_at = NULL,
		    apology_removed_by = $2,
		    apology_removed_reason = $3,
		    apology_removed_at = $4
		WHERE id = $1::uuid
		RETURNING id::text, guild_id, warning_id, channel_id, message_id,
		          user_id, admin_id, reason, rule_matched, message_snippet,
		          warning_count, apology_text, apology_at,
		          apology_removed_by, apology_removed_reason, apology_removed_at,
		          created_at
	`
	entry, err := scanShameBoardEntry(r.pool.QueryRow(ctx, query, entryID, moderatorID, reason, at))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUIDError(err) {
			return nil, domain.ErrShameEntryNotFound
		}
		return nil, fmt.Errorf("removing shame board apology: %w", err)
	}
	return entry, nil
}

// GetStats returns aggregate Shame Board statistics for a guild.
func (r *ShameBoardRepo) GetStats(ctx context.Context, guildID string) (*domain.ShameBoardStats, error) {
	const query = `
		SELECT
			COUNT(*)::int,
			COUNT(*) FILTER (WHERE apology_text <> '')::int,
			COUNT(*) FILTER (WHERE apology_removed_by <> '')::int
		FROM shame_board_entries
		WHERE guild_id = $1
	`
	stats := &domain.ShameBoardStats{}
	if err := r.pool.QueryRow(ctx, query, guildID).Scan(
		&stats.TotalEntries,
		&stats.ActiveApologies,
		&stats.RemovedApologies,
	); err != nil {
		return nil, fmt.Errorf("querying shame board stats: %w", err)
	}
	return stats, nil
}

func scanShameBoardEntry(row pgx.Row) (*domain.ShameBoardEntry, error) {
	e := &domain.ShameBoardEntry{}
	if err := row.Scan(
		&e.ID,
		&e.GuildID,
		&e.WarningID,
		&e.ChannelID,
		&e.MessageID,
		&e.UserID,
		&e.AdminID,
		&e.Reason,
		&e.RuleMatched,
		&e.MessageSnippet,
		&e.WarningCount,
		&e.ApologyText,
		&e.ApologyAt,
		&e.ApologyRemovedBy,
		&e.ApologyRemovedReason,
		&e.ApologyRemovedAt,
		&e.CreatedAt,
	); err != nil {
		return nil, err
	}
	return e, nil
}

func isInvalidUUIDError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "22P02"
}
