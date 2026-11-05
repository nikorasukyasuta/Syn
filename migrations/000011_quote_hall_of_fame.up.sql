-- 000011_quote_hall_of_fame.up.sql:
-- 1. Persist Quote Hall of Fame channel configuration and active weekly status quote
-- 2. Store questionable quotes submitted from text messages or voice calls
-- 3. Track community votes on quotes to determine the weekly winner for the bot's status

CREATE TABLE IF NOT EXISTS quote_config (
    guild_id               VARCHAR(32) PRIMARY KEY,
    channel_id             VARCHAR(32) NOT NULL DEFAULT '',
    active_winner_quote_id UUID,
    active_status_text     TEXT NOT NULL DEFAULT '',
    last_rollover_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS quotes (
    id                      UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    guild_id                VARCHAR(32) NOT NULL,
    content                 TEXT NOT NULL,
    author_id               VARCHAR(32) NOT NULL DEFAULT '',
    author_name             VARCHAR(100) NOT NULL DEFAULT '',
    submitter_id            VARCHAR(32) NOT NULL,
    submitter_name          VARCHAR(100) NOT NULL DEFAULT '',
    source_type             VARCHAR(16) NOT NULL DEFAULT 'text', -- 'text' or 'voice'
    source_channel_id       VARCHAR(32) NOT NULL DEFAULT '',
    source_message_id       VARCHAR(32) NOT NULL DEFAULT '',
    source_message_url      VARCHAR(256) NOT NULL DEFAULT '',
    hall_of_fame_message_id VARCHAR(32) NOT NULL DEFAULT '',
    context_notes           TEXT NOT NULL DEFAULT '',
    vote_count              INT NOT NULL DEFAULT 0,
    week_start              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_winner               BOOLEAN NOT NULL DEFAULT FALSE,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS quote_votes (
    quote_id                UUID NOT NULL REFERENCES quotes(id) ON DELETE CASCADE,
    user_id                 VARCHAR(32) NOT NULL,
    guild_id                VARCHAR(32) NOT NULL,
    voted_at                TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (quote_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_quotes_guild_week ON quotes (guild_id, week_start);
CREATE INDEX IF NOT EXISTS idx_quotes_vote_count ON quotes (guild_id, vote_count DESC);
CREATE INDEX IF NOT EXISTS idx_quotes_hof_msg ON quotes (hall_of_fame_message_id);

