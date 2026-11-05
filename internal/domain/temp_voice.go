package domain

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrTempVoiceNotFound is returned when a channel is not a tracked temporary voice channel.
	ErrTempVoiceNotFound = errors.New("not a temporary voice channel")
)

// TempVoiceChannel is a member-owned temporary voice channel that is deleted once empty.
type TempVoiceChannel struct {
	ChannelID string    `json:"channel_id"`
	GuildID   string    `json:"guild_id"`
	OwnerID   string    `json:"owner_id"`
	Locked    bool      `json:"locked"`
	CreatedAt time.Time `json:"created_at"`
}

// TempVoiceRepository defines persistence for temporary voice channels and creation bans.
type TempVoiceRepository interface {
	CreateChannel(ctx context.Context, ch *TempVoiceChannel) error
	ListChannels(ctx context.Context, guildID string) ([]*TempVoiceChannel, error)
	SetOwner(ctx context.Context, channelID, ownerID string) error
	SetLocked(ctx context.Context, channelID string, locked bool) error
	DeleteChannel(ctx context.Context, channelID string) error

	ListBans(ctx context.Context, guildID string) ([]string, error)
	CreateBan(ctx context.Context, guildID, userID, bannedBy string) error
	DeleteBan(ctx context.Context, guildID, userID string) error
}
