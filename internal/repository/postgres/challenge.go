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

// ChallengeRepo implements domain.TaskingChallengeRepository backed by PostgreSQL.
type ChallengeRepo struct {
	pool *pgxpool.Pool
}

// NewChallengeRepo constructs a new ChallengeRepo.
func NewChallengeRepo(pool *pgxpool.Pool) *ChallengeRepo {
	return &ChallengeRepo{pool: pool}
}

// UpsertChallenge creates or updates a challenge by (guild_id, slug) and populates its ID/timestamps.
func (r *ChallengeRepo) UpsertChallenge(ctx context.Context, ch *domain.TaskingChallenge) error {
	const query = `
		INSERT INTO tasking_challenges (
			guild_id, slug, title, total_days, prompts_channel_id, submissions_channel_id,
			completion_role_id, guide_message_id, assets_dir, code_prefix,
			post_time, timezone, first_post_at, started_at, status,
			window_days, catchup_enabled, daily_points, completion_bonus_points,
			created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19,
			$20, $21
		)
		ON CONFLICT (guild_id, slug) DO UPDATE SET
			title = EXCLUDED.title,
			total_days = EXCLUDED.total_days,
			prompts_channel_id = EXCLUDED.prompts_channel_id,
			submissions_channel_id = EXCLUDED.submissions_channel_id,
			completion_role_id = EXCLUDED.completion_role_id,
			assets_dir = EXCLUDED.assets_dir,
			code_prefix = EXCLUDED.code_prefix,
			daily_points = EXCLUDED.daily_points,
			completion_bonus_points = EXCLUDED.completion_bonus_points,
			updated_at = EXCLUDED.updated_at
		RETURNING id::text, guide_message_id, post_time, timezone, first_post_at, started_at,
		          status, window_days, catchup_enabled, created_at, updated_at
	`
	now := time.Now().UTC()
	if ch.CreatedAt.IsZero() {
		ch.CreatedAt = now
	}
	ch.UpdatedAt = now
	if ch.Status == "" {
		ch.Status = domain.ChallengeStatusDraft
	}

	err := r.pool.QueryRow(
		ctx, query,
		ch.GuildID, ch.Slug, ch.Title, ch.TotalDays, ch.PromptsChannelID, ch.SubmissionsChannelID,
		ch.CompletionRoleID, ch.GuideMessageID, ch.AssetsDir, ch.CodePrefix,
		ch.PostTime, ch.Timezone, ch.FirstPostAt, ch.StartedAt, ch.Status,
		ch.WindowDays, ch.CatchupEnabled, ch.DailyPoints, ch.CompletionBonusPoints,
		ch.CreatedAt, ch.UpdatedAt,
	).Scan(
		&ch.ID, &ch.GuideMessageID, &ch.PostTime, &ch.Timezone, &ch.FirstPostAt, &ch.StartedAt,
		&ch.Status, &ch.WindowDays, &ch.CatchupEnabled, &ch.CreatedAt, &ch.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upserting tasking challenge: %w", err)
	}
	return nil
}

// GetLatestChallenge returns the most recently updated challenge for a guild.
func (r *ChallengeRepo) GetLatestChallenge(ctx context.Context, guildID string) (*domain.TaskingChallenge, error) {
	const query = `
		SELECT id::text, guild_id, slug, title, total_days,
		       prompts_channel_id, submissions_channel_id, completion_role_id,
		       guide_message_id, assets_dir, code_prefix,
		       post_time, timezone, first_post_at, started_at, status,
		       window_days, catchup_enabled, daily_points, completion_bonus_points,
		       created_at, updated_at
		FROM tasking_challenges
		WHERE guild_id = $1
		ORDER BY (CASE WHEN status = 'active' THEN 0 ELSE 1 END), updated_at DESC
		LIMIT 1
	`
	ch, err := scanChallenge(r.pool.QueryRow(ctx, query, guildID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrChallengeNotFound
		}
		return nil, fmt.Errorf("querying latest tasking challenge: %w", err)
	}
	return ch, nil
}

// GetChallengeByID loads a challenge by its UUID.
func (r *ChallengeRepo) GetChallengeByID(ctx context.Context, challengeID string) (*domain.TaskingChallenge, error) {
	const query = `
		SELECT id::text, guild_id, slug, title, total_days,
		       prompts_channel_id, submissions_channel_id, completion_role_id,
		       guide_message_id, assets_dir, code_prefix,
		       post_time, timezone, first_post_at, started_at, status,
		       window_days, catchup_enabled, daily_points, completion_bonus_points,
		       created_at, updated_at
		FROM tasking_challenges
		WHERE id = $1::uuid
	`
	ch, err := scanChallenge(r.pool.QueryRow(ctx, query, challengeID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUIDError(err) {
			return nil, domain.ErrChallengeNotFound
		}
		return nil, fmt.Errorf("querying tasking challenge by id: %w", err)
	}
	return ch, nil
}

func (r *ChallengeRepo) UpdateChallengeSchedule(
	ctx context.Context,
	challengeID, postTime, timezone string,
	firstPostAt, startedAt time.Time,
	status string,
) error {
	const query = `
		UPDATE tasking_challenges
		SET post_time = $2,
		    timezone = $3,
		    first_post_at = $4,
		    started_at = $5,
		    status = $6,
		    updated_at = NOW()
		WHERE id = $1::uuid
	`
	tag, err := r.pool.Exec(ctx, query, challengeID, postTime, timezone, firstPostAt, startedAt, status)
	if err != nil {
		return fmt.Errorf("updating challenge schedule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChallengeNotFound
	}
	return nil
}

func (r *ChallengeRepo) UpdateChallengeStatus(ctx context.Context, challengeID, status string) error {
	const query = `
		UPDATE tasking_challenges
		SET status = $2, updated_at = NOW()
		WHERE id = $1::uuid
	`
	tag, err := r.pool.Exec(ctx, query, challengeID, status)
	if err != nil {
		return fmt.Errorf("updating challenge status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChallengeNotFound
	}
	return nil
}

func (r *ChallengeRepo) UpdateChallengeGuideMessageID(ctx context.Context, challengeID, messageID string) error {
	const query = `
		UPDATE tasking_challenges
		SET guide_message_id = $2, updated_at = NOW()
		WHERE id = $1::uuid
	`
	_, err := r.pool.Exec(ctx, query, challengeID, messageID)
	if err != nil {
		return fmt.Errorf("updating challenge guide message id: %w", err)
	}
	return nil
}

func (r *ChallengeRepo) UpdateChallengeCatchup(ctx context.Context, challengeID string, enabled bool) error {
	const query = `
		UPDATE tasking_challenges
		SET catchup_enabled = $2, updated_at = NOW()
		WHERE id = $1::uuid
	`
	tag, err := r.pool.Exec(ctx, query, challengeID, enabled)
	if err != nil {
		return fmt.Errorf("updating challenge catchup flag: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChallengeNotFound
	}
	return nil
}

func (r *ChallengeRepo) UpdateChallengeWindowDays(ctx context.Context, challengeID string, windowDays int) error {
	const query = `
		UPDATE tasking_challenges
		SET window_days = $2, updated_at = NOW()
		WHERE id = $1::uuid
	`
	tag, err := r.pool.Exec(ctx, query, challengeID, windowDays)
	if err != nil {
		return fmt.Errorf("updating challenge window days: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChallengeNotFound
	}
	return nil
}

func (r *ChallengeRepo) UpsertDay(ctx context.Context, day *domain.TaskingChallengeDay) error {
	const query = `
		INSERT INTO tasking_challenge_days (
			challenge_id, day_number, code, title, description, image_path, image_url, prompt_message_id, posted_at
		) VALUES (
			$1::uuid, $2, $3, $4, $5, $6, $7, $8, $9
		)
		ON CONFLICT (challenge_id, day_number) DO UPDATE SET
			code = EXCLUDED.code,
			title = EXCLUDED.title,
			description = EXCLUDED.description,
			image_path = EXCLUDED.image_path,
			image_url = EXCLUDED.image_url
	`
	_, err := r.pool.Exec(
		ctx, query,
		day.ChallengeID, day.DayNumber, day.Code, day.Title, day.Description,
		day.ImagePath, day.ImageURL, day.PromptMessageID, day.PostedAt,
	)
	if err != nil {
		return fmt.Errorf("upserting challenge day %d: %w", day.DayNumber, err)
	}
	return nil
}

func (r *ChallengeRepo) ListDays(ctx context.Context, challengeID string) ([]*domain.TaskingChallengeDay, error) {
	const query = `
		SELECT challenge_id::text, day_number, code, title, description,
		       image_path, image_url, prompt_message_id, posted_at
		FROM tasking_challenge_days
		WHERE challenge_id = $1::uuid
		ORDER BY day_number ASC
	`
	rows, err := r.pool.Query(ctx, query, challengeID)
	if err != nil {
		return nil, fmt.Errorf("listing challenge days: %w", err)
	}
	defer rows.Close()

	var days []*domain.TaskingChallengeDay
	for rows.Next() {
		d := &domain.TaskingChallengeDay{}
		if err := rows.Scan(
			&d.ChallengeID, &d.DayNumber, &d.Code, &d.Title, &d.Description,
			&d.ImagePath, &d.ImageURL, &d.PromptMessageID, &d.PostedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning challenge day: %w", err)
		}
		days = append(days, d)
	}
	return days, rows.Err()
}

func (r *ChallengeRepo) GetDayByNumber(ctx context.Context, challengeID string, dayNum int) (*domain.TaskingChallengeDay, error) {
	const query = `
		SELECT challenge_id::text, day_number, code, title, description,
		       image_path, image_url, prompt_message_id, posted_at
		FROM tasking_challenge_days
		WHERE challenge_id = $1::uuid AND day_number = $2
	`
	d := &domain.TaskingChallengeDay{}
	err := r.pool.QueryRow(ctx, query, challengeID, dayNum).Scan(
		&d.ChallengeID, &d.DayNumber, &d.Code, &d.Title, &d.Description,
		&d.ImagePath, &d.ImageURL, &d.PromptMessageID, &d.PostedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrChallengeDayNotFound
		}
		return nil, fmt.Errorf("querying challenge day %d: %w", dayNum, err)
	}
	return d, nil
}

func (r *ChallengeRepo) GetDayByCode(ctx context.Context, challengeID, code string) (*domain.TaskingChallengeDay, error) {
	const query = `
		SELECT challenge_id::text, day_number, code, title, description,
		       image_path, image_url, prompt_message_id, posted_at
		FROM tasking_challenge_days
		WHERE challenge_id = $1::uuid AND UPPER(code) = UPPER($2)
	`
	d := &domain.TaskingChallengeDay{}
	err := r.pool.QueryRow(ctx, query, challengeID, code).Scan(
		&d.ChallengeID, &d.DayNumber, &d.Code, &d.Title, &d.Description,
		&d.ImagePath, &d.ImageURL, &d.PromptMessageID, &d.PostedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrChallengeDayNotFound
		}
		return nil, fmt.Errorf("querying challenge day by code %q: %w", code, err)
	}
	return d, nil
}

// MarkDayPosted atomically records that a day's prompt has been posted so the scheduler never double-posts.
func (r *ChallengeRepo) MarkDayPosted(ctx context.Context, challengeID string, dayNum int, promptMessageID string, postedAt time.Time) error {
	const query = `
		UPDATE tasking_challenge_days
		SET prompt_message_id = $3, posted_at = $4
		WHERE challenge_id = $1::uuid AND day_number = $2 AND posted_at IS NULL
	`
	tag, err := r.pool.Exec(ctx, query, challengeID, dayNum, promptMessageID, postedAt)
	if err != nil {
		return fmt.Errorf("marking challenge day posted: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChallengeDayAlreadyPosted
	}
	return nil
}

// ForceMarkDayPosted updates prompt_message_id and posted_at even if the day was previously posted (used on staff repost).
func (r *ChallengeRepo) ForceMarkDayPosted(ctx context.Context, challengeID string, dayNum int, promptMessageID string, postedAt time.Time) error {
	const query = `
		UPDATE tasking_challenge_days
		SET prompt_message_id = $3, posted_at = $4
		WHERE challenge_id = $1::uuid AND day_number = $2
	`
	tag, err := r.pool.Exec(ctx, query, challengeID, dayNum, promptMessageID, postedAt)
	if err != nil {
		return fmt.Errorf("force-marking challenge day posted: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrChallengeDayNotFound
	}
	return nil
}

func (r *ChallengeRepo) CreateSubmission(ctx context.Context, sub *domain.TaskingChallengeSubmission) error {
	const query = `
		INSERT INTO tasking_challenge_submissions (
			challenge_id, guild_id, day_number, code, user_id,
			submission_channel_id, submission_message_id, thread_id, review_message_id,
			content_snippet, status, created_at
		) VALUES (
			$1::uuid, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12
		)
		RETURNING id::text, created_at
	`
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = time.Now().UTC()
	}
	if sub.Status == "" {
		sub.Status = domain.ChallengeSubmissionPending
	}
	err := r.pool.QueryRow(
		ctx, query,
		sub.ChallengeID, sub.GuildID, sub.DayNumber, sub.Code, sub.UserID,
		sub.SubmissionChannelID, sub.SubmissionMessageID, sub.ThreadID, sub.ReviewMessageID,
		sub.ContentSnippet, sub.Status, sub.CreatedAt,
	).Scan(&sub.ID, &sub.CreatedAt)
	if err != nil {
		return fmt.Errorf("creating challenge submission: %w", err)
	}
	return nil
}

func (r *ChallengeRepo) UpdateSubmissionThreadAndReview(ctx context.Context, submissionID, threadID, reviewMessageID string) error {
	const query = `
		UPDATE tasking_challenge_submissions
		SET thread_id = $2, review_message_id = $3
		WHERE id = $1::uuid
	`
	_, err := r.pool.Exec(ctx, query, submissionID, threadID, reviewMessageID)
	if err != nil {
		return fmt.Errorf("updating submission thread/review ids: %w", err)
	}
	return nil
}

func (r *ChallengeRepo) GetSubmissionByID(ctx context.Context, submissionID string) (*domain.TaskingChallengeSubmission, error) {
	const query = `
		SELECT id::text, challenge_id::text, guild_id, day_number, code, user_id,
		       submission_channel_id, submission_message_id, thread_id, review_message_id,
		       content_snippet, status, reviewed_by_id, review_reason, reviewed_at,
		       points_awarded, created_at
		FROM tasking_challenge_submissions
		WHERE id = $1::uuid
	`
	sub, err := scanSubmission(r.pool.QueryRow(ctx, query, submissionID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUIDError(err) {
			return nil, domain.ErrChallengeSubmissionNotFound
		}
		return nil, fmt.Errorf("querying challenge submission: %w", err)
	}
	return sub, nil
}

// HasBlockingSubmission returns true if the user already has a pending or approved submission for the day.
// Denied submissions do NOT block, allowing members to fix and resubmit.
func (r *ChallengeRepo) HasBlockingSubmission(ctx context.Context, challengeID, userID string, dayNum int) (bool, string, error) {
	const query = `
		SELECT status
		FROM tasking_challenge_submissions
		WHERE challenge_id = $1::uuid
		  AND user_id = $2
		  AND day_number = $3
		  AND status IN ('pending', 'approved')
		ORDER BY (CASE WHEN status = 'approved' THEN 0 ELSE 1 END)
		LIMIT 1
	`
	var status string
	err := r.pool.QueryRow(ctx, query, challengeID, userID, dayNum).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, "", nil
		}
		return false, "", fmt.Errorf("checking blocking challenge submission: %w", err)
	}
	return true, status, nil
}

// ReviewSubmission atomically transitions a pending submission to approved or denied.
func (r *ChallengeRepo) ReviewSubmission(
	ctx context.Context,
	submissionID, status, reviewerID, reason string,
	reviewedAt time.Time,
	pointsAwarded int,
) (*domain.TaskingChallengeSubmission, error) {
	const query = `
		UPDATE tasking_challenge_submissions
		SET status = $2,
		    reviewed_by_id = $3,
		    review_reason = $4,
		    reviewed_at = $5,
		    points_awarded = $6
		WHERE id = $1::uuid AND status = 'pending'
		RETURNING id::text, challenge_id::text, guild_id, day_number, code, user_id,
		          submission_channel_id, submission_message_id, thread_id, review_message_id,
		          content_snippet, status, reviewed_by_id, review_reason, reviewed_at,
		          points_awarded, created_at
	`
	sub, err := scanSubmission(r.pool.QueryRow(ctx, query, submissionID, status, reviewerID, reason, reviewedAt, pointsAwarded))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Distinguish between not found vs already reviewed
			existing, getErr := r.GetSubmissionByID(ctx, submissionID)
			if getErr != nil {
				return nil, getErr
			}
			return existing, domain.ErrChallengeSubmissionAlreadyReviewed
		}
		if isInvalidUUIDError(err) {
			return nil, domain.ErrChallengeSubmissionNotFound
		}
		return nil, fmt.Errorf("reviewing challenge submission: %w", err)
	}
	return sub, nil
}

func (r *ChallengeRepo) ListPendingSubmissions(ctx context.Context, challengeID string, limit int) ([]*domain.TaskingChallengeSubmission, error) {
	if limit <= 0 {
		limit = 20
	}
	const query = `
		SELECT id::text, challenge_id::text, guild_id, day_number, code, user_id,
		       submission_channel_id, submission_message_id, thread_id, review_message_id,
		       content_snippet, status, reviewed_by_id, review_reason, reviewed_at,
		       points_awarded, created_at
		FROM tasking_challenge_submissions
		WHERE challenge_id = $1::uuid AND status = 'pending'
		ORDER BY created_at ASC
		LIMIT $2
	`
	rows, err := r.pool.Query(ctx, query, challengeID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing pending challenge submissions: %w", err)
	}
	defer rows.Close()

	var subs []*domain.TaskingChallengeSubmission
	for rows.Next() {
		sub, err := scanSubmission(rows)
		if err != nil {
			return nil, err
		}
		subs = append(subs, sub)
	}
	return subs, rows.Err()
}

func (r *ChallengeRepo) ListUserSubmissions(ctx context.Context, challengeID, userID string) ([]*domain.TaskingChallengeSubmission, error) {
	const query = `
		SELECT id::text, challenge_id::text, guild_id, day_number, code, user_id,
		       submission_channel_id, submission_message_id, thread_id, review_message_id,
		       content_snippet, status, reviewed_by_id, review_reason, reviewed_at,
		       points_awarded, created_at
		FROM tasking_challenge_submissions
		WHERE challenge_id = $1::uuid AND user_id = $2
		ORDER BY day_number ASC, created_at DESC
	`
	rows, err := r.pool.Query(ctx, query, challengeID, userID)
	if err != nil {
		return nil, fmt.Errorf("listing user challenge submissions: %w", err)
	}
	defer rows.Close()

	var subs []*domain.TaskingChallengeSubmission
	for rows.Next() {
		sub, err := scanSubmission(rows)
		if err != nil {
			return nil, err
		}
		subs = append(subs, sub)
	}
	return subs, rows.Err()
}

func (r *ChallengeRepo) CountUserApprovedDays(ctx context.Context, challengeID, userID string) (int, error) {
	const query = `
		SELECT COUNT(DISTINCT day_number)::int
		FROM tasking_challenge_submissions
		WHERE challenge_id = $1::uuid AND user_id = $2 AND status = 'approved'
	`
	var count int
	if err := r.pool.QueryRow(ctx, query, challengeID, userID).Scan(&count); err != nil {
		return 0, fmt.Errorf("counting user approved challenge days: %w", err)
	}
	return count, nil
}

func (r *ChallengeRepo) GetLeaderboard(ctx context.Context, challengeID string, limit int) ([]*domain.ChallengeLeaderboardEntry, error) {
	if limit <= 0 {
		limit = 15
	}
	const query = `
		SELECT s.user_id,
		       COUNT(DISTINCT s.day_number)::int AS completed_days,
		       (c.user_id IS NOT NULL) AS completed_all,
		       MAX(COALESCE(s.reviewed_at, s.created_at)) AS last_approved
		FROM tasking_challenge_submissions s
		LEFT JOIN tasking_challenge_completions c
		       ON c.challenge_id = s.challenge_id AND c.user_id = s.user_id
		WHERE s.challenge_id = $1::uuid AND s.status = 'approved'
		GROUP BY s.user_id, c.user_id
		ORDER BY completed_days DESC, last_approved ASC
		LIMIT $2
	`
	rows, err := r.pool.Query(ctx, query, challengeID, limit)
	if err != nil {
		return nil, fmt.Errorf("querying challenge leaderboard: %w", err)
	}
	defer rows.Close()

	var entries []*domain.ChallengeLeaderboardEntry
	for rows.Next() {
		e := &domain.ChallengeLeaderboardEntry{}
		if err := rows.Scan(&e.UserID, &e.CompletedDays, &e.CompletedAll, &e.LastApproved); err != nil {
			return nil, fmt.Errorf("scanning leaderboard entry: %w", err)
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// RecordCompletion atomically inserts a 30/30 completion record, returning true only on the first insert.
func (r *ChallengeRepo) RecordCompletion(ctx context.Context, comp *domain.TaskingChallengeCompletion) (bool, error) {
	const query = `
		INSERT INTO tasking_challenge_completions (
			challenge_id, guild_id, user_id, completed_at, bonus_points_awarded, role_granted
		) VALUES (
			$1::uuid, $2, $3, $4, $5, $6
		)
		ON CONFLICT (challenge_id, user_id) DO NOTHING
	`
	if comp.CompletedAt.IsZero() {
		comp.CompletedAt = time.Now().UTC()
	}
	tag, err := r.pool.Exec(ctx, query, comp.ChallengeID, comp.GuildID, comp.UserID, comp.CompletedAt, comp.BonusPointsAwarded, comp.RoleGranted)
	if err != nil {
		return false, fmt.Errorf("recording challenge completion: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (r *ChallengeRepo) MarkCompletionRoleGranted(ctx context.Context, challengeID, userID string) error {
	const query = `
		UPDATE tasking_challenge_completions
		SET role_granted = TRUE
		WHERE challenge_id = $1::uuid AND user_id = $2
	`
	_, err := r.pool.Exec(ctx, query, challengeID, userID)
	if err != nil {
		return fmt.Errorf("marking completion role granted: %w", err)
	}
	return nil
}

func (r *ChallengeRepo) GetCompletion(ctx context.Context, challengeID, userID string) (*domain.TaskingChallengeCompletion, error) {
	const query = `
		SELECT challenge_id::text, guild_id, user_id, completed_at, bonus_points_awarded, role_granted
		FROM tasking_challenge_completions
		WHERE challenge_id = $1::uuid AND user_id = $2
	`
	c := &domain.TaskingChallengeCompletion{}
	err := r.pool.QueryRow(ctx, query, challengeID, userID).Scan(
		&c.ChallengeID, &c.GuildID, &c.UserID, &c.CompletedAt, &c.BonusPointsAwarded, &c.RoleGranted,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("querying challenge completion: %w", err)
	}
	return c, nil
}

func scanChallenge(row pgx.Row) (*domain.TaskingChallenge, error) {
	ch := &domain.TaskingChallenge{}
	if err := row.Scan(
		&ch.ID, &ch.GuildID, &ch.Slug, &ch.Title, &ch.TotalDays,
		&ch.PromptsChannelID, &ch.SubmissionsChannelID, &ch.CompletionRoleID,
		&ch.GuideMessageID, &ch.AssetsDir, &ch.CodePrefix,
		&ch.PostTime, &ch.Timezone, &ch.FirstPostAt, &ch.StartedAt, &ch.Status,
		&ch.WindowDays, &ch.CatchupEnabled, &ch.DailyPoints, &ch.CompletionBonusPoints,
		&ch.CreatedAt, &ch.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return ch, nil
}

func scanSubmission(row pgx.Row) (*domain.TaskingChallengeSubmission, error) {
	s := &domain.TaskingChallengeSubmission{}
	if err := row.Scan(
		&s.ID, &s.ChallengeID, &s.GuildID, &s.DayNumber, &s.Code, &s.UserID,
		&s.SubmissionChannelID, &s.SubmissionMessageID, &s.ThreadID, &s.ReviewMessageID,
		&s.ContentSnippet, &s.Status, &s.ReviewedByID, &s.ReviewReason, &s.ReviewedAt,
		&s.PointsAwarded, &s.CreatedAt,
	); err != nil {
		return nil, err
	}
	return s, nil
}
