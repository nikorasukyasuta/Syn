package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrQuoteChannelNotConfigured = errors.New("quote hall of fame channel is not configured")
	ErrQuoteNotFound             = errors.New("quote not found")
	ErrSelfVoteNotAllowed        = errors.New("you cannot vote for your own quote")
	ErrQuoteContentEmpty         = errors.New("quote content cannot be empty")
	ErrAuthorRequired            = errors.New("quote author or speaker is required")
)

const (
	DefaultQuoteChannelName = "questionable-quotes"
	QuoteSourceText         = "text"
	QuoteSourceVoice        = "voice"
	MaxDiscordStatusLength  = 128
)

// Quote represents a questionable out-of-context quote submitted for the Hall of Fame.
type Quote struct {
	ID                  string
	GuildID             string
	Content             string
	AuthorID            string // Discord User ID of the speaker
	AuthorName          string // Username or display name
	SubmitterID         string // Discord User ID of who submitted the quote
	SubmitterName       string
	SourceType          string // "text" or "voice"
	SourceChannelID     string
	SourceMessageID     string
	SourceMessageURL    string
	HallOfFameMessageID string // Message ID in the Hall of Fame channel
	ContextNotes        string // Optional explanation / context
	VoteCount           int
	WeekStart           time.Time
	IsWinner            bool
	CreatedAt           time.Time
}

// QuoteConfig holds the guild's Questionable Quote Hall of Fame channel and active status quote.
type QuoteConfig struct {
	GuildID             string
	ChannelID           string
	ActiveWinnerQuoteID string
	ActiveStatusText    string
	LastRolloverAt      time.Time
	UpdatedAt           time.Time
}

// QuoteRepository defines database operations for questionable quotes and community voting.
type QuoteRepository interface {
	SaveConfig(ctx context.Context, cfg *QuoteConfig) error
	GetConfig(ctx context.Context, guildID string) (*QuoteConfig, error)
	CreateQuote(ctx context.Context, q *Quote) error
	GetQuote(ctx context.Context, id string) (*Quote, error)
	GetQuoteByMessageID(ctx context.Context, hallOfFameMessageID string) (*Quote, error)
	UpdateHallOfFameMessageID(ctx context.Context, id, messageID string) error
	ToggleVote(ctx context.Context, quoteID, userID, guildID string) (voted bool, newCount int, err error)
	HasVoted(ctx context.Context, quoteID, userID string) (bool, error)
	GetWeeklyLeaderboard(ctx context.Context, guildID string, weekStart time.Time, limit int) ([]*Quote, error)
	GetTopQuoteForWeek(ctx context.Context, guildID string, weekStart time.Time) (*Quote, error)
	MarkWinner(ctx context.Context, guildID, quoteID, statusText string) error
	DeleteQuote(ctx context.Context, id string) error
}

// StartOfWeek returns Sunday 00:00:00 UTC for the given time.
func StartOfWeek(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day()-int(t.Weekday()), 0, 0, 0, 0, time.UTC)
}

// FormatQuoteStatus formats a quote and author into Discord's 128-character custom status string.
func FormatQuoteStatus(content, authorName string) string {
	content = strings.TrimSpace(content)
	content = strings.ReplaceAll(content, "\n", " ")
	authorName = strings.TrimSpace(authorName)

	suffix := ""
	if authorName != "" {
		suffix = " — " + authorName
	}

	full := fmt.Sprintf("“%s”%s", content, suffix)
	runes := []rune(full)
	if len(runes) <= MaxDiscordStatusLength {
		return full
	}

	// Truncate quote content to fit within 128 characters: “<content>...” — <author>
	available := MaxDiscordStatusLength - len([]rune(suffix)) - 5 // for quotes and ellipsis
	if available < 10 {
		available = 10
	}
	contentRunes := []rune(content)
	if len(contentRunes) > available {
		content = string(contentRunes[:available]) + "..."
	}
	return fmt.Sprintf("“%s”%s", content, suffix)
}

