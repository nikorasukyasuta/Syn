-- 000014_shame_board.up.sql
-- Shame Board feature for server-wide moderation transparency on warnings,
-- including shamed-user-only apologies and moderator/admin apology removal.

CREATE TABLE IF NOT EXISTS shame_board_config (
    guild_id   TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS shame_board_entries (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    guild_id               TEXT NOT NULL,
    warning_id             TEXT NOT NULL DEFAULT '',
    channel_id             TEXT NOT NULL,
    message_id             TEXT NOT NULL DEFAULT '',
    user_id                TEXT NOT NULL,
    admin_id               TEXT NOT NULL,
    reason                 TEXT NOT NULL,
    rule_matched           TEXT NOT NULL DEFAULT '',
    message_snippet        TEXT NOT NULL DEFAULT '',
    warning_count          INT NOT NULL DEFAULT 1,
    apology_text           TEXT NOT NULL DEFAULT '',
    apology_at             TIMESTAMPTZ,
    apology_removed_by     TEXT NOT NULL DEFAULT '',
    apology_removed_reason TEXT NOT NULL DEFAULT '',
    apology_removed_at     TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_shame_board_entries_guild_created
    ON shame_board_entries (guild_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_shame_board_entries_guild_user
    ON shame_board_entries (guild_id, user_id);
