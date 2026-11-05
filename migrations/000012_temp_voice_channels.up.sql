-- 000012_temp_voice_channels.up.sql:
-- 1. Track temporary/private voice channels (owner + lock state) so they survive bot restarts
-- 2. Track members barred from creating/managing temporary voice channels

CREATE TABLE IF NOT EXISTS temp_voice_channels (
    channel_id VARCHAR(32) PRIMARY KEY,
    guild_id   VARCHAR(32) NOT NULL,
    owner_id   VARCHAR(32) NOT NULL,
    locked     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_temp_voice_channels_guild ON temp_voice_channels (guild_id);

CREATE TABLE IF NOT EXISTS temp_voice_bans (
    guild_id   VARCHAR(32) NOT NULL,
    user_id    VARCHAR(32) NOT NULL,
    banned_by  VARCHAR(32) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (guild_id, user_id)
);
