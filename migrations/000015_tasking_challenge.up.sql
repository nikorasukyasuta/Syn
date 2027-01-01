-- 000015_tasking_challenge.up.sql
-- Monthly Tasking Challenge (e.g. January 31-Day Tasking Challenge):
-- scheduled daily photo prompts with simple codes, dedicated submissions channel/forum
-- with discussion threads, indefinite staff Approve/Deny review buttons,
-- +5 points per approved day, 2-day rolling window with Admin-only catch-up toggle,
-- and immediate Utopia Ascendant role + 50 bonus points on 31/31 completion.

CREATE TABLE IF NOT EXISTS tasking_challenges (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    guild_id                TEXT NOT NULL,
    slug                    TEXT NOT NULL,
    title                   TEXT NOT NULL,
    total_days              INT NOT NULL DEFAULT 31,
    prompts_channel_id      TEXT NOT NULL,
    submissions_channel_id  TEXT NOT NULL,
    completion_role_id      TEXT NOT NULL DEFAULT '',
    guide_message_id        TEXT NOT NULL DEFAULT '',
    assets_dir              TEXT NOT NULL DEFAULT '',
    code_prefix             TEXT NOT NULL DEFAULT 'JAN',
    post_time               TEXT NOT NULL DEFAULT '',
    timezone                TEXT NOT NULL DEFAULT 'UTC',
    first_post_at           TIMESTAMPTZ,
    started_at              TIMESTAMPTZ,
    status                  TEXT NOT NULL DEFAULT 'draft',
    window_days             INT NOT NULL DEFAULT 2,
    catchup_enabled         BOOLEAN NOT NULL DEFAULT FALSE,
    daily_points            INT NOT NULL DEFAULT 5,
    completion_bonus_points INT NOT NULL DEFAULT 50,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (guild_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_tasking_challenges_guild_status
    ON tasking_challenges (guild_id, status, updated_at DESC);

CREATE TABLE IF NOT EXISTS tasking_challenge_days (
    challenge_id      UUID NOT NULL REFERENCES tasking_challenges(id) ON DELETE CASCADE,
    day_number        INT NOT NULL,
    code              TEXT NOT NULL,
    title             TEXT NOT NULL DEFAULT '',
    description       TEXT NOT NULL DEFAULT '',
    image_path        TEXT NOT NULL DEFAULT '',
    image_url         TEXT NOT NULL DEFAULT '',
    prompt_message_id TEXT NOT NULL DEFAULT '',
    posted_at         TIMESTAMPTZ,
    PRIMARY KEY (challenge_id, day_number),
    UNIQUE (challenge_id, code)
);

CREATE TABLE IF NOT EXISTS tasking_challenge_submissions (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id          UUID NOT NULL REFERENCES tasking_challenges(id) ON DELETE CASCADE,
    guild_id              TEXT NOT NULL,
    day_number            INT NOT NULL,
    code                  TEXT NOT NULL,
    user_id               TEXT NOT NULL,
    submission_channel_id TEXT NOT NULL,
    submission_message_id TEXT NOT NULL,
    thread_id             TEXT NOT NULL DEFAULT '',
    review_message_id     TEXT NOT NULL DEFAULT '',
    content_snippet       TEXT NOT NULL DEFAULT '',
    status                TEXT NOT NULL DEFAULT 'pending',
    reviewed_by_id        TEXT NOT NULL DEFAULT '',
    review_reason         TEXT NOT NULL DEFAULT '',
    reviewed_at           TIMESTAMPTZ,
    points_awarded        INT NOT NULL DEFAULT 0,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tasking_challenge_submissions_user_day
    ON tasking_challenge_submissions (challenge_id, user_id, day_number, status);

CREATE INDEX IF NOT EXISTS idx_tasking_challenge_submissions_pending
    ON tasking_challenge_submissions (challenge_id, status, created_at ASC);

CREATE TABLE IF NOT EXISTS tasking_challenge_completions (
    challenge_id         UUID NOT NULL REFERENCES tasking_challenges(id) ON DELETE CASCADE,
    guild_id             TEXT NOT NULL,
    user_id              TEXT NOT NULL,
    completed_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    bonus_points_awarded INT NOT NULL DEFAULT 50,
    role_granted         BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (challenge_id, user_id)
);
