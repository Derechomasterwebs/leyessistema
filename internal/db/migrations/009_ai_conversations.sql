-- Cloud-synced AI chat conversations with 30-day TTL (extendable only in the last 10 days)
-- and server-side pending state so replies survive browser tab/app close mid-generation.

CREATE TABLE IF NOT EXISTS user_ai_chats (
    telegram_id      INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    id               TEXT NOT NULL,
    title            TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    summarized_count INTEGER NOT NULL DEFAULT 0,
    messages_json    TEXT NOT NULL DEFAULT '[]',
    pending          INTEGER NOT NULL DEFAULT 0,
    pending_error    TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    expires_at       INTEGER NOT NULL,
    PRIMARY KEY (telegram_id, id)
);
CREATE INDEX IF NOT EXISTS idx_user_ai_chats_user ON user_ai_chats(telegram_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_ai_chats_expires ON user_ai_chats(expires_at);
