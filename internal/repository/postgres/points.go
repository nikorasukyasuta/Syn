package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syn/internal/domain"
)

// PointsRepo implements domain.PointsRepository backed by PostgreSQL.
type PointsRepo struct {
	pool *pgxpool.Pool
}

// NewPointsRepo constructs a new PointsRepo.
func NewPointsRepo(pool *pgxpool.Pool) *PointsRepo {
	return &PointsRepo{pool: pool}
}

// SaveConfig upserts the Community Points & Level System channel and role configuration.
func (r *PointsRepo) SaveConfig(ctx context.Context, cfg *domain.PointsConfig) error {
	const query = `
		INSERT INTO points_config (
			guild_id, channel_id, guide_message_id, log_channel_id,
			level_1_role_id, level_2_role_id, level_3_role_id, level_4_role_id, updated_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7, $8, NOW()
		)
		ON CONFLICT (guild_id) DO UPDATE SET
			channel_id       = EXCLUDED.channel_id,
			guide_message_id = EXCLUDED.guide_message_id,
			log_channel_id   = EXCLUDED.log_channel_id,
			level_1_role_id  = EXCLUDED.level_1_role_id,
			level_2_role_id  = EXCLUDED.level_2_role_id,
			level_3_role_id  = EXCLUDED.level_3_role_id,
			level_4_role_id  = EXCLUDED.level_4_role_id,
			updated_at       = NOW()
	`
	_, err := r.pool.Exec(ctx, query,
		cfg.GuildID,
		cfg.ChannelID,
		cfg.GuideMessageID,
		cfg.LogChannelID,
		cfg.Level1RoleID,
		cfg.Level2RoleID,
		cfg.Level3RoleID,
		cfg.Level4RoleID,
	)
	if err != nil {
		return fmt.Errorf("saving points config: %w", err)
	}
	return nil
}

// GetConfig returns the Community Points configuration for a guild, or nil if not configured.
func (r *PointsRepo) GetConfig(ctx context.Context, guildID string) (*domain.PointsConfig, error) {
	const query = `
		SELECT
			guild_id, channel_id, guide_message_id, log_channel_id,
			level_1_role_id, level_2_role_id, level_3_role_id, level_4_role_id, updated_at
		FROM points_config
		WHERE guild_id = $1
	`
	cfg := &domain.PointsConfig{}
	err := r.pool.QueryRow(ctx, query, guildID).Scan(
		&cfg.GuildID,
		&cfg.ChannelID,
		&cfg.GuideMessageID,
		&cfg.LogChannelID,
		&cfg.Level1RoleID,
		&cfg.Level2RoleID,
		&cfg.Level3RoleID,
		&cfg.Level4RoleID,
		&cfg.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying points config: %w", err)
	}
	return cfg, nil
}

// GetMemberPoints retrieves a member's point balance and highest unlocked level.
// If the member has no row yet, returns a default Level 1 (0 points) record.
func (r *PointsRepo) GetMemberPoints(ctx context.Context, guildID, userID string) (*domain.MemberPoints, error) {
	const query = `
		SELECT guild_id, user_id, points, highest_level, last_checkin_date, updated_at
		FROM member_points
		WHERE guild_id = $1 AND user_id = $2
	`
	mp := &domain.MemberPoints{}
	err := r.pool.QueryRow(ctx, query, guildID, userID).Scan(
		&mp.GuildID,
		&mp.UserID,
		&mp.Points,
		&mp.HighestLevel,
		&mp.LastCheckinDate,
		&mp.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &domain.MemberPoints{
				GuildID:      guildID,
				UserID:       userID,
				Points:       0,
				HighestLevel: domain.LevelCurious,
				UpdatedAt:    time.Now().UTC(),
			}, nil
		}
		return nil, fmt.Errorf("querying member points: %w", err)
	}
	if mp.HighestLevel < domain.LevelCurious {
		mp.HighestLevel = domain.LevelCurious
	}
	return mp, nil
}

// ApplyPointsTransaction atomically updates a member's points, enforces the daily check-in cap
// and the "once a level is unlocked, it remains unlocked" rule, and writes an immutable audit log entry.
func (r *PointsRepo) ApplyPointsTransaction(
	ctx context.Context,
	guildID, userID, actorID, activityKey string,
	delta int,
	reason string,
	checkinDate *time.Time,
) (*domain.AwardResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("beginning points transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curPoints int
	var curHighest int
	var lastCheckin *time.Time
	var updatedAt time.Time

	const lockQuery = `
		SELECT points, highest_level, last_checkin_date, updated_at
		FROM member_points
		WHERE guild_id = $1 AND user_id = $2
		FOR UPDATE
	`
	err = tx.QueryRow(ctx, lockQuery, guildID, userID).Scan(&curPoints, &curHighest, &lastCheckin, &updatedAt)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("locking member points row: %w", err)
		}
		curPoints = 0
		curHighest = domain.LevelCurious
	}
	if curHighest < domain.LevelCurious {
		curHighest = domain.LevelCurious
	}

	if checkinDate != nil {
		targetDay := checkinDate.UTC().Format("2006-01-02")
		if lastCheckin != nil && lastCheckin.UTC().Format("2006-01-02") == targetDay {
			return &domain.AwardResult{
				Member: &domain.MemberPoints{
					GuildID:         guildID,
					UserID:          userID,
					Points:          curPoints,
					HighestLevel:    curHighest,
					LastCheckinDate: lastCheckin,
					UpdatedAt:       updatedAt,
				},
				PreviousLevel:    curHighest,
				NewLevel:         curHighest,
				LeveledUp:        false,
				AlreadyCheckedIn: true,
			}, nil
		}
	}

	newPoints := curPoints + delta
	if newPoints < 0 {
		newPoints = 0
	}

	calculatedLevel := domain.LevelForPoints(newPoints)
	newHighest := curHighest
	if calculatedLevel > newHighest {
		newHighest = calculatedLevel
	}

	newCheckin := lastCheckin
	if checkinDate != nil {
		dayUTC := time.Date(checkinDate.UTC().Year(), checkinDate.UTC().Month(), checkinDate.UTC().Day(), 0, 0, 0, 0, time.UTC)
		newCheckin = &dayUTC
	}

	const upsertQuery = `
		INSERT INTO member_points (
			guild_id, user_id, points, highest_level, last_checkin_date, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, NOW()
		)
		ON CONFLICT (guild_id, user_id) DO UPDATE SET
			points            = EXCLUDED.points,
			highest_level     = EXCLUDED.highest_level,
			last_checkin_date = EXCLUDED.last_checkin_date,
			updated_at        = NOW()
		RETURNING updated_at
	`
	if err := tx.QueryRow(ctx, upsertQuery, guildID, userID, newPoints, newHighest, newCheckin).Scan(&updatedAt); err != nil {
		return nil, fmt.Errorf("upserting member points: %w", err)
	}

	entry := &domain.PointsAuditEntry{
		GuildID:     guildID,
		UserID:      userID,
		ActorID:     actorID,
		ActivityKey: activityKey,
		PointsDelta: delta,
		PointsAfter: newPoints,
		LevelBefore: curHighest,
		LevelAfter:  newHighest,
		Reason:      strings.TrimSpace(reason),
	}

	const insertAudit = `
		INSERT INTO points_audit_log (
			guild_id, user_id, actor_id, activity_key,
			points_delta, points_after, level_before, level_after, reason, created_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7, $8, $9, NOW()
		)
		RETURNING id::text, created_at
	`
	if err := tx.QueryRow(
		ctx, insertAudit,
		entry.GuildID, entry.UserID, entry.ActorID, entry.ActivityKey,
		entry.PointsDelta, entry.PointsAfter, entry.LevelBefore, entry.LevelAfter, entry.Reason,
	).Scan(&entry.ID, &entry.CreatedAt); err != nil {
		return nil, fmt.Errorf("inserting points audit log: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("committing points transaction: %w", err)
	}

	return &domain.AwardResult{
		Member: &domain.MemberPoints{
			GuildID:         guildID,
			UserID:          userID,
			Points:          newPoints,
			HighestLevel:    newHighest,
			LastCheckinDate: newCheckin,
			UpdatedAt:       updatedAt,
		},
		AuditEntry:       entry,
		PreviousLevel:    curHighest,
		NewLevel:         newHighest,
		LeveledUp:        newHighest > curHighest,
		AlreadyCheckedIn: false,
	}, nil
}

// GetLeaderboard returns the top members ordered by points descending.
func (r *PointsRepo) GetLeaderboard(ctx context.Context, guildID string, limit int) ([]*domain.MemberPoints, error) {
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	const query = `
		SELECT guild_id, user_id, points, highest_level, last_checkin_date, updated_at
		FROM member_points
		WHERE guild_id = $1
		ORDER BY points DESC, highest_level DESC, updated_at ASC
		LIMIT $2
	`
	rows, err := r.pool.Query(ctx, query, guildID, limit)
	if err != nil {
		return nil, fmt.Errorf("querying points leaderboard: %w", err)
	}
	defer rows.Close()

	var list []*domain.MemberPoints
	for rows.Next() {
		mp := &domain.MemberPoints{}
		if err := rows.Scan(
			&mp.GuildID, &mp.UserID, &mp.Points, &mp.HighestLevel, &mp.LastCheckinDate, &mp.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning leaderboard row: %w", err)
		}
		list = append(list, mp)
	}
	return list, rows.Err()
}

// ListAuditLogs returns recent points audit log entries for the guild (optionally filtered by userID).
func (r *PointsRepo) ListAuditLogs(ctx context.Context, guildID, filterUserID string, limit int) ([]*domain.PointsAuditEntry, error) {
	if limit <= 0 || limit > 50 {
		limit = 15
	}

	var (
		rows pgx.Rows
		err  error
	)
	if strings.TrimSpace(filterUserID) != "" {
		const queryUser = `
			SELECT id::text, guild_id, user_id, actor_id, activity_key,
			       points_delta, points_after, level_before, level_after, reason, created_at
			FROM points_audit_log
			WHERE guild_id = $1 AND user_id = $2
			ORDER BY created_at DESC
			LIMIT $3
		`
		rows, err = r.pool.Query(ctx, queryUser, guildID, strings.TrimSpace(filterUserID), limit)
	} else {
		const queryAll = `
			SELECT id::text, guild_id, user_id, actor_id, activity_key,
			       points_delta, points_after, level_before, level_after, reason, created_at
			FROM points_audit_log
			WHERE guild_id = $1
			ORDER BY created_at DESC
			LIMIT $2
		`
		rows, err = r.pool.Query(ctx, queryAll, guildID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("querying points audit logs: %w", err)
	}
	defer rows.Close()

	var out []*domain.PointsAuditEntry
	for rows.Next() {
		e := &domain.PointsAuditEntry{}
		if err := rows.Scan(
			&e.ID, &e.GuildID, &e.UserID, &e.ActorID, &e.ActivityKey,
			&e.PointsDelta, &e.PointsAfter, &e.LevelBefore, &e.LevelAfter, &e.Reason, &e.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning points audit entry: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListInactiveMembers returns all members in the guild who have unlocked Level 2+
// and whose last activity (both updated_at and last_checkin_date) is older than inactiveBefore.
func (r *PointsRepo) ListInactiveMembers(ctx context.Context, guildID string, inactiveBefore time.Time) ([]*domain.MemberPoints, error) {
	cutoffUTC := inactiveBefore.UTC()
	cutoffDate := cutoffUTC.Format("2006-01-02")

	const query = `
		SELECT guild_id, user_id, points, highest_level, last_checkin_date, updated_at
		FROM member_points
		WHERE guild_id = $1
		  AND highest_level >= 2
		  AND updated_at < $2
		  AND (last_checkin_date IS NULL OR last_checkin_date < $3::date)
	`
	rows, err := r.pool.Query(ctx, query, guildID, cutoffUTC, cutoffDate)
	if err != nil {
		return nil, fmt.Errorf("querying inactive members for perk sweep: %w", err)
	}
	defer rows.Close()

	var list []*domain.MemberPoints
	for rows.Next() {
		mp := &domain.MemberPoints{}
		if err := rows.Scan(
			&mp.GuildID, &mp.UserID, &mp.Points, &mp.HighestLevel, &mp.LastCheckinDate, &mp.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning inactive member row: %w", err)
		}
		list = append(list, mp)
	}
	return list, rows.Err()
}
