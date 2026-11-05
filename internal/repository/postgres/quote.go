package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syn/internal/domain"
)

// QuoteRepo implements domain.QuoteRepository backed by PostgreSQL.
type QuoteRepo struct {
	pool *pgxpool.Pool
}

// NewQuoteRepo constructs a new QuoteRepo.
func NewQuoteRepo(pool *pgxpool.Pool) *QuoteRepo {
	return &QuoteRepo{pool: pool}
}

// SaveConfig upserts the Quote Hall of Fame channel and status configuration.
func (r *QuoteRepo) SaveConfig(ctx context.Context, cfg *domain.QuoteConfig) error {
	const query = `
		INSERT INTO quote_config (
			guild_id, channel_id, active_winner_quote_id, active_status_text, last_rollover_at, updated_at
		) VALUES (
			$1, $2, NULLIF($3, '')::uuid, $4, $5, NOW()
		)
		ON CONFLICT (guild_id) DO UPDATE SET
			channel_id             = EXCLUDED.channel_id,
			active_winner_quote_id = EXCLUDED.active_winner_quote_id,
			active_status_text     = EXCLUDED.active_status_text,
			last_rollover_at       = EXCLUDED.last_rollover_at,
			updated_at             = NOW()
	`
	_, err := r.pool.Exec(ctx, query,
		cfg.GuildID,
		cfg.ChannelID,
		cfg.ActiveWinnerQuoteID,
		cfg.ActiveStatusText,
		cfg.LastRolloverAt,
	)
	if err != nil {
		return fmt.Errorf("saving quote config: %w", err)
	}
	return nil
}

// GetConfig returns the Quote Hall of Fame configuration for a guild, or nil if not configured.
func (r *QuoteRepo) GetConfig(ctx context.Context, guildID string) (*domain.QuoteConfig, error) {
	const query = `
		SELECT
			guild_id,
			channel_id,
			COALESCE(active_winner_quote_id::text, ''),
			active_status_text,
			last_rollover_at,
			updated_at
		FROM quote_config
		WHERE guild_id = $1
	`
	cfg := &domain.QuoteConfig{}
	err := r.pool.QueryRow(ctx, query, guildID).Scan(
		&cfg.GuildID,
		&cfg.ChannelID,
		&cfg.ActiveWinnerQuoteID,
		&cfg.ActiveStatusText,
		&cfg.LastRolloverAt,
		&cfg.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying quote config: %w", err)
	}
	return cfg, nil
}

// CreateQuote inserts a new questionable quote record and returns its generated ID.
func (r *QuoteRepo) CreateQuote(ctx context.Context, q *domain.Quote) error {
	const query = `
		INSERT INTO quotes (
			guild_id, content, author_id, author_name,
			submitter_id, submitter_name, source_type,
			source_channel_id, source_message_id, source_message_url,
			hall_of_fame_message_id, context_notes, vote_count,
			week_start, is_winner, created_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7,
			$8, $9, $10,
			$11, $12, $13,
			$14, $15, NOW()
		)
		RETURNING id::text, created_at
	`
	err := r.pool.QueryRow(ctx, query,
		q.GuildID,
		q.Content,
		q.AuthorID,
		q.AuthorName,
		q.SubmitterID,
		q.SubmitterName,
		q.SourceType,
		q.SourceChannelID,
		q.SourceMessageID,
		q.SourceMessageURL,
		q.HallOfFameMessageID,
		q.ContextNotes,
		q.VoteCount,
		q.WeekStart,
		q.IsWinner,
	).Scan(&q.ID, &q.CreatedAt)
	if err != nil {
		return fmt.Errorf("inserting quote: %w", err)
	}
	return nil
}

// GetQuote fetches a single quote by its primary key UUID.
func (r *QuoteRepo) GetQuote(ctx context.Context, id string) (*domain.Quote, error) {
	const query = `
		SELECT
			id::text, guild_id, content, author_id, author_name,
			submitter_id, submitter_name, source_type,
			source_channel_id, source_message_id, source_message_url,
			hall_of_fame_message_id, context_notes, vote_count,
			week_start, is_winner, created_at
		FROM quotes
		WHERE id = $1::uuid
	`
	q := &domain.Quote{}
	err := r.pool.QueryRow(ctx, query, id).Scan(
		&q.ID, &q.GuildID, &q.Content, &q.AuthorID, &q.AuthorName,
		&q.SubmitterID, &q.SubmitterName, &q.SourceType,
		&q.SourceChannelID, &q.SourceMessageID, &q.SourceMessageURL,
		&q.HallOfFameMessageID, &q.ContextNotes, &q.VoteCount,
		&q.WeekStart, &q.IsWinner, &q.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrQuoteNotFound
		}
		return nil, fmt.Errorf("querying quote %s: %w", id, err)
	}
	return q, nil
}

// GetQuoteByMessageID retrieves a quote by its Hall of Fame Discord message ID.
func (r *QuoteRepo) GetQuoteByMessageID(ctx context.Context, hallOfFameMessageID string) (*domain.Quote, error) {
	const query = `
		SELECT
			id::text, guild_id, content, author_id, author_name,
			submitter_id, submitter_name, source_type,
			source_channel_id, source_message_id, source_message_url,
			hall_of_fame_message_id, context_notes, vote_count,
			week_start, is_winner, created_at
		FROM quotes
		WHERE hall_of_fame_message_id = $1
	`
	q := &domain.Quote{}
	err := r.pool.QueryRow(ctx, query, hallOfFameMessageID).Scan(
		&q.ID, &q.GuildID, &q.Content, &q.AuthorID, &q.AuthorName,
		&q.SubmitterID, &q.SubmitterName, &q.SourceType,
		&q.SourceChannelID, &q.SourceMessageID, &q.SourceMessageURL,
		&q.HallOfFameMessageID, &q.ContextNotes, &q.VoteCount,
		&q.WeekStart, &q.IsWinner, &q.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrQuoteNotFound
		}
		return nil, fmt.Errorf("querying quote by message %s: %w", hallOfFameMessageID, err)
	}
	return q, nil
}

// UpdateHallOfFameMessageID saves the Discord message ID of the post in the Quote Hall of Fame channel.
func (r *QuoteRepo) UpdateHallOfFameMessageID(ctx context.Context, id, messageID string) error {
	const query = `
		UPDATE quotes
		SET hall_of_fame_message_id = $2
		WHERE id = $1::uuid
	`
	_, err := r.pool.Exec(ctx, query, id, messageID)
	if err != nil {
		return fmt.Errorf("updating hall of fame message ID: %w", err)
	}
	return nil
}

// ToggleVote casts or withdraws a user's vote for a quote, atomically updating the quote's vote count.
func (r *QuoteRepo) ToggleVote(ctx context.Context, quoteID, userID, guildID string) (bool, int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, 0, fmt.Errorf("starting vote transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Check if vote already exists
	const checkQuery = `
		SELECT 1 FROM quote_votes WHERE quote_id = $1::uuid AND user_id = $2
	`
	var dummy int
	err = tx.QueryRow(ctx, checkQuery, quoteID, userID).Scan(&dummy)

	voted := false
	if err == nil {
		// Existing vote: remove it
		const deleteQuery = `
			DELETE FROM quote_votes WHERE quote_id = $1::uuid AND user_id = $2
		`
		if _, dErr := tx.Exec(ctx, deleteQuery, quoteID, userID); dErr != nil {
			return false, 0, fmt.Errorf("deleting vote: %w", dErr)
		}
		voted = false
	} else if errors.Is(err, pgx.ErrNoRows) {
		// New vote: insert it
		const insertQuery = `
			INSERT INTO quote_votes (quote_id, user_id, guild_id, voted_at)
			VALUES ($1::uuid, $2, $3, NOW())
			ON CONFLICT (quote_id, user_id) DO NOTHING
		`
		if _, iErr := tx.Exec(ctx, insertQuery, quoteID, userID, guildID); iErr != nil {
			return false, 0, fmt.Errorf("inserting vote: %w", iErr)
		}
		voted = true
	} else {
		return false, 0, fmt.Errorf("checking existing vote: %w", err)
	}

	// 2. Synchronize and return new vote count
	const updateCountQuery = `
		UPDATE quotes
		SET vote_count = (SELECT COUNT(*) FROM quote_votes WHERE quote_id = $1::uuid)
		WHERE id = $1::uuid
		RETURNING vote_count
	`
	var newCount int
	if uErr := tx.QueryRow(ctx, updateCountQuery, quoteID).Scan(&newCount); uErr != nil {
		return false, 0, fmt.Errorf("updating quote vote count: %w", uErr)
	}

	if cErr := tx.Commit(ctx); cErr != nil {
		return false, 0, fmt.Errorf("committing vote transaction: %w", cErr)
	}

	return voted, newCount, nil
}

// HasVoted reports whether a user has cast a vote for a given quote.
func (r *QuoteRepo) HasVoted(ctx context.Context, quoteID, userID string) (bool, error) {
	const query = `
		SELECT EXISTS(
			SELECT 1 FROM quote_votes WHERE quote_id = $1::uuid AND user_id = $2
		)
	`
	var exists bool
	err := r.pool.QueryRow(ctx, query, quoteID, userID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("checking vote existence: %w", err)
	}
	return exists, nil
}

// GetWeeklyLeaderboard retrieves quotes for a specific week sorted by vote count descending.
func (r *QuoteRepo) GetWeeklyLeaderboard(ctx context.Context, guildID string, weekStart time.Time, limit int) ([]*domain.Quote, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	const query = `
		SELECT
			id::text, guild_id, content, author_id, author_name,
			submitter_id, submitter_name, source_type,
			source_channel_id, source_message_id, source_message_url,
			hall_of_fame_message_id, context_notes, vote_count,
			week_start, is_winner, created_at
		FROM quotes
		WHERE guild_id = $1 AND week_start = $2
		ORDER BY vote_count DESC, created_at ASC
		LIMIT $3
	`
	rows, err := r.pool.Query(ctx, query, guildID, weekStart, limit)
	if err != nil {
		return nil, fmt.Errorf("querying weekly leaderboard: %w", err)
	}
	defer rows.Close()

	var list []*domain.Quote
	for rows.Next() {
		q := &domain.Quote{}
		if err := rows.Scan(
			&q.ID, &q.GuildID, &q.Content, &q.AuthorID, &q.AuthorName,
			&q.SubmitterID, &q.SubmitterName, &q.SourceType,
			&q.SourceChannelID, &q.SourceMessageID, &q.SourceMessageURL,
			&q.HallOfFameMessageID, &q.ContextNotes, &q.VoteCount,
			&q.WeekStart, &q.IsWinner, &q.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning leaderboard quote: %w", err)
		}
		list = append(list, q)
	}
	return list, nil
}

// GetTopQuoteForWeek retrieves the quote with the most votes in a given week (must have >= 1 vote).
func (r *QuoteRepo) GetTopQuoteForWeek(ctx context.Context, guildID string, weekStart time.Time) (*domain.Quote, error) {
	const query = `
		SELECT
			id::text, guild_id, content, author_id, author_name,
			submitter_id, submitter_name, source_type,
			source_channel_id, source_message_id, source_message_url,
			hall_of_fame_message_id, context_notes, vote_count,
			week_start, is_winner, created_at
		FROM quotes
		WHERE guild_id = $1 AND week_start = $2 AND vote_count > 0
		ORDER BY vote_count DESC, created_at ASC
		LIMIT 1
	`
	q := &domain.Quote{}
	err := r.pool.QueryRow(ctx, query, guildID, weekStart).Scan(
		&q.ID, &q.GuildID, &q.Content, &q.AuthorID, &q.AuthorName,
		&q.SubmitterID, &q.SubmitterName, &q.SourceType,
		&q.SourceChannelID, &q.SourceMessageID, &q.SourceMessageURL,
		&q.HallOfFameMessageID, &q.ContextNotes, &q.VoteCount,
		&q.WeekStart, &q.IsWinner, &q.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // No quotes or no votes this week
		}
		return nil, fmt.Errorf("querying top quote for week: %w", err)
	}
	return q, nil
}

// MarkWinner marks a quote as a winner and sets it as the active status in quote_config.
func (r *QuoteRepo) MarkWinner(ctx context.Context, guildID, quoteID, statusText string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("starting winner transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const updateQuote = `
		UPDATE quotes
		SET is_winner = true
		WHERE id = $1::uuid AND guild_id = $2
	`
	if _, err := tx.Exec(ctx, updateQuote, quoteID, guildID); err != nil {
		return fmt.Errorf("marking quote as winner: %w", err)
	}

	const upsertConfig = `
		INSERT INTO quote_config (
			guild_id, active_winner_quote_id, active_status_text, last_rollover_at, updated_at
		) VALUES (
			$1, $2::uuid, $3, NOW(), NOW()
		)
		ON CONFLICT (guild_id) DO UPDATE SET
			active_winner_quote_id = EXCLUDED.active_winner_quote_id,
			active_status_text     = EXCLUDED.active_status_text,
			last_rollover_at       = NOW(),
			updated_at             = NOW()
	`
	if _, err := tx.Exec(ctx, upsertConfig, guildID, quoteID, statusText); err != nil {
		return fmt.Errorf("updating quote_config winner: %w", err)
	}

	return tx.Commit(ctx)
}

// DeleteQuote removes a quote and its associated votes from the database.
func (r *QuoteRepo) DeleteQuote(ctx context.Context, id string) error {
	const query = `
		DELETE FROM quotes WHERE id = $1::uuid
	`
	_, err := r.pool.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("deleting quote %s: %w", id, err)
	}
	return nil
}

