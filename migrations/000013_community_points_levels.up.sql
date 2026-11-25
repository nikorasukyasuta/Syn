-- 000013_community_points_levels.up.sql
-- 1. Persist Kink Utopia Community Points & Level System channel and role configuration
-- 2. Track member points, highest unlocked level (never decreases automatically), and daily check-in date
-- 3. Maintain an immutable points audit log for staff overview and accountability

CREATE TABLE IF NOT EXISTS points_config (
    guild_id         VARCHAR(32) PRIMARY KEY,
    channel_id       VARCHAR(32) NOT NULL DEFAULT '',
    guide_message_id VARCHAR(32) NOT NULL DEFAULT '',
    log_channel_id   VARCHAR(32) NOT NULL DEFAULT '',
    level_1_role_id  VARCHAR(32) NOT NULL DEFAULT '',
    level_2_role_id  VARCHAR(32) NOT NULL DEFAULT '',
    level_3_role_id  VARCHAR(32) NOT NULL DEFAULT '',
    level_4_role_id  VARCHAR(32) NOT NULL DEFAULT '',
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS member_points (
    guild_id          VARCHAR(32) NOT NULL,
    user_id           VARCHAR(32) NOT NULL,
    points            INT NOT NULL DEFAULT 0,
    highest_level     INT NOT NULL DEFAULT 1,
    last_checkin_date DATE,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (guild_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_member_points_leaderboard
    ON member_points (guild_id, points DESC, highest_level DESC);

CREATE TABLE IF NOT EXISTS points_audit_log (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    guild_id     VARCHAR(32) NOT NULL,
    user_id      VARCHAR(32) NOT NULL,
    actor_id     VARCHAR(32) NOT NULL DEFAULT '',
    activity_key VARCHAR(64) NOT NULL,
    points_delta INT NOT NULL,
    points_after INT NOT NULL,
    level_before INT NOT NULL DEFAULT 1,
    level_after  INT NOT NULL DEFAULT 1,
    reason       TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_points_audit_guild_created
    ON points_audit_log (guild_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_points_audit_guild_user
    ON points_audit_log (guild_id, user_id, created_at DESC);
