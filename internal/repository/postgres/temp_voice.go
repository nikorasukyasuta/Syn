package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"syn/internal/domain"
)

// TempVoiceRepo implements domain.TempVoiceRepository backed by PostgreSQL.
type TempVoiceRepo struct {
	pool *pgxpool.Pool
}

// NewTempVoiceRepo constructs a new TempVoiceRepo.
func NewTempVoiceRepo(pool *pgxpool.Pool) *TempVoiceRepo {
	return &TempVoiceRepo{pool: pool}
}

// CreateChannel records a newly created temporary voice channel.
func (r *TempVoiceRepo) CreateChannel(ctx context.Context, ch *domain.TempVoiceChannel) error {
	const query = `
		INSERT INTO temp_voice_channels (channel_id, guild_id, owner_id, locked)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (channel_id) DO UPDATE SET owner_id = EXCLUDED.owner_id, locked = EXCLUDED.locked
	`
	if _, err := r.pool.Exec(ctx, query, ch.ChannelID, ch.GuildID, ch.OwnerID, ch.Locked); err != nil {
		return fmt.Errorf("creating temp voice channel: %w", err)
	}
	return nil
}

// ListChannels returns all tracked temporary voice channels for a guild.
func (r *TempVoiceRepo) ListChannels(ctx context.Context, guildID string) ([]*domain.TempVoiceChannel, error) {
	const query = `
		SELECT channel_id, guild_id, owner_id, locked, created_at
		FROM temp_voice_channels WHERE guild_id = $1
	`
	rows, err := r.pool.Query(ctx, query, guildID)
	if err != nil {
		return nil, fmt.Errorf("listing temp voice channels: %w", err)
	}
	defer rows.Close()

	var out []*domain.TempVoiceChannel
	for rows.Next() {
		ch := &domain.TempVoiceChannel{}
		if err := rows.Scan(&ch.ChannelID, &ch.GuildID, &ch.OwnerID, &ch.Locked, &ch.CreatedAt); err != nil {
			return nil, fmt.Errorf("scanning temp voice channel: %w", err)
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// SetOwner changes the owner of a temporary voice channel.
func (r *TempVoiceRepo) SetOwner(ctx context.Context, channelID, ownerID string) error {
	if _, err := r.pool.Exec(ctx, `UPDATE temp_voice_channels SET owner_id = $2 WHERE channel_id = $1`, channelID, ownerID); err != nil {
		return fmt.Errorf("setting temp voice owner: %w", err)
	}
	return nil
}

// SetLocked persists the lock state of a temporary voice channel.
func (r *TempVoiceRepo) SetLocked(ctx context.Context, channelID string, locked bool) error {
	if _, err := r.pool.Exec(ctx, `UPDATE temp_voice_channels SET locked = $2 WHERE channel_id = $1`, channelID, locked); err != nil {
		return fmt.Errorf("setting temp voice lock state: %w", err)
	}
	return nil
}

// DeleteChannel removes a temporary voice channel record.
func (r *TempVoiceRepo) DeleteChannel(ctx context.Context, channelID string) error {
	if _, err := r.pool.Exec(ctx, `DELETE FROM temp_voice_channels WHERE channel_id = $1`, channelID); err != nil {
		return fmt.Errorf("deleting temp voice channel: %w", err)
	}
	return nil
}

// ListBans returns the user IDs barred from creating temporary voice channels.
func (r *TempVoiceRepo) ListBans(ctx context.Context, guildID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT user_id FROM temp_voice_bans WHERE guild_id = $1`, guildID)
	if err != nil {
		return nil, fmt.Errorf("listing temp voice bans: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning temp voice ban: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// CreateBan bars a member from creating or managing temporary voice channels.
func (r *TempVoiceRepo) CreateBan(ctx context.Context, guildID, userID, bannedBy string) error {
	const query = `
		INSERT INTO temp_voice_bans (guild_id, user_id, banned_by) VALUES ($1, $2, $3)
		ON CONFLICT (guild_id, user_id) DO UPDATE SET banned_by = EXCLUDED.banned_by
	`
	if _, err := r.pool.Exec(ctx, query, guildID, userID, bannedBy); err != nil {
		return fmt.Errorf("creating temp voice ban: %w", err)
	}
	return nil
}

// DeleteBan restores a member's ability to create temporary voice channels.
func (r *TempVoiceRepo) DeleteBan(ctx context.Context, guildID, userID string) error {
	if _, err := r.pool.Exec(ctx, `DELETE FROM temp_voice_bans WHERE guild_id = $1 AND user_id = $2`, guildID, userID); err != nil {
		return fmt.Errorf("deleting temp voice ban: %w", err)
	}
	return nil
}
