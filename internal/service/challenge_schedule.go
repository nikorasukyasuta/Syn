package service

import (
	"context"
	"fmt"
	"time"

	"syn/internal/domain"
)

// StartChallenge activates the challenge's daily posting schedule using the staff-provided
// post time (e.g. "12:00" or "9:00 AM") and timezone (e.g. "EST", "America/New_York", "UTC").
// If postDay1Now is true, Day 1 is anchored to today's schedule slot so it posts immediately
// (or via the caller), and Day 2 posts tomorrow at the configured post time.
func (s *ChallengeService) StartChallenge(
	ctx context.Context,
	guildID, rawPostTime, rawTimezone string,
	postDay1Now bool,
	actorID string,
) (*domain.TaskingChallenge, time.Time, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, time.Time{}, err
	}

	hour, minute, canonicalTime, canonicalTZ, loc, err := domain.ParseScheduleTimeAndZone(rawPostTime, rawTimezone)
	if err != nil {
		return nil, time.Time{}, err
	}

	now := s.nowUTC()
	localNow := now.In(loc)
	todaySlot := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, minute, 0, 0, loc)

	firstPostLocal := todaySlot
	if !postDay1Now && localNow.After(todaySlot) {
		firstPostLocal = todaySlot.AddDate(0, 0, 1)
	}
	firstPostUTC := firstPostLocal.UTC()

	if err := s.repo.UpdateChallengeSchedule(ctx, ch.ID, canonicalTime, canonicalTZ, firstPostUTC, now, domain.ChallengeStatusActive); err != nil {
		return nil, time.Time{}, err
	}

	ch.PostTime = canonicalTime
	ch.Timezone = canonicalTZ
	ch.FirstPostAt = &firstPostUTC
	ch.StartedAt = &now
	ch.Status = domain.ChallengeStatusActive
	s.cacheChallenge(ch)

	s.logAudit(ctx, actorID, ch.ID, fmt.Sprintf("CHALLENGE_STARTED:%s at %s %s (first=%s)", ch.Slug, canonicalTime, canonicalTZ, firstPostLocal.Format(time.RFC3339)))
	return ch, firstPostLocal, nil
}

// ScheduledTimeForDay returns the scheduled posting timestamp (in the challenge's timezone)
// for a 1-indexed day number, handling DST transitions safely via AddDate.
func (s *ChallengeService) ScheduledTimeForDay(ch *domain.TaskingChallenge, dayNum int) (time.Time, bool) {
	if ch == nil || ch.FirstPostAt == nil || dayNum < 1 {
		return time.Time{}, false
	}
	loc, err := time.LoadLocation(ch.Timezone)
	if err != nil {
		loc = time.UTC
	}
	firstLocal := ch.FirstPostAt.In(loc)
	return firstLocal.AddDate(0, 0, dayNum-1), true
}

// NextDueDay checks whether the guild's active challenge has an unposted day whose scheduled
// posting time has arrived. Returns (ch, nil, nil) if nothing is due yet.
func (s *ChallengeService) NextDueDay(ctx context.Context, guildID string) (*domain.TaskingChallenge, *domain.TaskingChallengeDay, error) {
	if s.repo == nil || guildID == "" {
		return nil, nil, nil
	}
	ch, err := s.repo.GetLatestChallenge(ctx, guildID)
	if err != nil {
		if err == domain.ErrChallengeNotFound {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	s.cacheChallenge(ch)

	if ch.Status != domain.ChallengeStatusActive || ch.FirstPostAt == nil {
		return ch, nil, nil
	}

	days, err := s.repo.ListDays(ctx, ch.ID)
	if err != nil {
		return ch, nil, err
	}

	var nextUnposted *domain.TaskingChallengeDay
	for _, d := range days {
		if d.PostedAt == nil {
			nextUnposted = d
			break
		}
	}

	if nextUnposted == nil {
		// All days have been posted; transition challenge to completed (submissions & reviews still stay open!)
		_ = s.repo.UpdateChallengeStatus(ctx, ch.ID, domain.ChallengeStatusCompleted)
		ch.Status = domain.ChallengeStatusCompleted
		s.cacheChallenge(ch)
		return ch, nil, nil
	}

	dueAt, ok := s.ScheduledTimeForDay(ch, nextUnposted.DayNumber)
	if !ok {
		return ch, nil, nil
	}
	if s.nowUTC().Before(dueAt.UTC()) {
		return ch, nil, nil
	}
	return ch, nextUnposted, nil
}

// NextUnpostedDay returns the next unposted day regardless of schedule (used by /challenge-staff post-now).
func (s *ChallengeService) NextUnpostedDay(ctx context.Context, guildID string) (*domain.TaskingChallenge, *domain.TaskingChallengeDay, error) {
	ch, err := s.GetChallenge(ctx, guildID)
	if err != nil {
		return nil, nil, err
	}
	days, err := s.repo.ListDays(ctx, ch.ID)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range days {
		if d.PostedAt == nil {
			return ch, d, nil
		}
	}
	return ch, nil, domain.ErrChallengeDayAlreadyPosted
}

// MarkDayPosted atomically records that a day's prompt was posted to the daily prompts channel.
func (s *ChallengeService) MarkDayPosted(ctx context.Context, challengeID string, dayNum int, promptMessageID string) error {
	if s.repo == nil {
		return domain.ErrChallengeNotFound
	}
	return s.repo.MarkDayPosted(ctx, challengeID, dayNum, promptMessageID, s.nowUTC())
}

// ForceMarkDayPosted updates prompt_message_id and posted_at when Staff explicitly reposts a day.
func (s *ChallengeService) ForceMarkDayPosted(ctx context.Context, challengeID string, dayNum int, promptMessageID string) error {
	if s.repo == nil {
		return domain.ErrChallengeNotFound
	}
	return s.repo.ForceMarkDayPosted(ctx, challengeID, dayNum, promptMessageID, s.nowUTC())
}
