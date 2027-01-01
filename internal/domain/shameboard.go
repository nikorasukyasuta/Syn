package domain

import (
	"context"
	"errors"
	"time"
)

const (
	// MaxShameApologyLength caps the apology length so it fits safely inside Discord embed fields.
	MaxShameApologyLength = 1000
	// DefaultApologyRemovalReason is recorded when a moderator removes an apology without custom notes.
	DefaultApologyRemovalReason = "Apology was not contrite"
)

var (
	// ErrShameBoardNotConfigured indicates no Shame Board channel has been configured for the guild.
	ErrShameBoardNotConfigured = errors.New("shame board channel is not configured")
	// ErrShameEntryNotFound indicates the requested Shame Board post does not exist.
	ErrShameEntryNotFound = errors.New("shame board entry not found")
	// ErrShameNotTargetUser indicates someone other than the shamed user attempted to submit an apology.
	ErrShameNotTargetUser = errors.New("only the warned member may submit or edit an apology on this post")
	// ErrShameNotModerator indicates a non-moderator attempted to remove an apology.
	ErrShameNotModerator = errors.New("only moderators and admins may remove an apology")
	// ErrShameApologyEmpty indicates the submitted apology was blank.
	ErrShameApologyEmpty = errors.New("apology text cannot be empty")
	// ErrShameApologyTooLong indicates the submitted apology exceeded MaxShameApologyLength.
	ErrShameApologyTooLong = errors.New("apology text exceeds maximum length")
	// ErrShameNoApologyToRemove indicates there is currently no active apology on the post.
	ErrShameNoApologyToRemove = errors.New("there is no active apology to remove")
)

// ShameBoardConfig stores the configured Shame Board channel for a guild.
type ShameBoardConfig struct {
	GuildID   string
	ChannelID string
	UpdatedAt time.Time
}

// ShameBoardEntry represents a single public warning entry posted to the Shame Board.
type ShameBoardEntry struct {
	ID                   string
	GuildID              string
	WarningID            string
	ChannelID            string
	MessageID            string
	UserID               string
	AdminID              string
	Reason               string
	RuleMatched          string
	MessageSnippet       string
	WarningCount         int
	ApologyText          string
	ApologyAt            *time.Time
	ApologyRemovedBy     string
	ApologyRemovedReason string
	ApologyRemovedAt     *time.Time
	CreatedAt            time.Time
}

// ShameBoardStats summarizes Shame Board activity for a guild.
type ShameBoardStats struct {
	TotalEntries     int
	ActiveApologies  int
	RemovedApologies int
}

// ShameBoardRepository defines persistence operations for the Shame Board feature.
type ShameBoardRepository interface {
	GetConfig(ctx context.Context, guildID string) (*ShameBoardConfig, error)
	SaveConfig(ctx context.Context, cfg *ShameBoardConfig) error
	CreateEntry(ctx context.Context, entry *ShameBoardEntry) error
	UpdateMessageID(ctx context.Context, entryID, messageID string) error
	GetEntryByID(ctx context.Context, entryID string) (*ShameBoardEntry, error)
	SetApology(ctx context.Context, entryID, apologyText string, at time.Time) (*ShameBoardEntry, error)
	RemoveApology(ctx context.Context, entryID, moderatorID, reason string, at time.Time) (*ShameBoardEntry, error)
	GetStats(ctx context.Context, guildID string) (*ShameBoardStats, error)
}
