-- Session metadata for displaying active devices and revoking other sessions.
-- Separate table keyed by token_hash keeps migration 100% idempotent.

CREATE TABLE IF NOT EXISTS ai_session_meta (
    token_hash   TEXT PRIMARY KEY REFERENCES ai_sessions(token_hash) ON DELETE CASCADE,
    session_id   TEXT NOT NULL UNIQUE,
    telegram_id  INTEGER NOT NULL,
    ip           TEXT NOT NULL DEFAULT '',
    user_agent   TEXT NOT NULL DEFAULT '',
    device_label TEXT NOT NULL DEFAULT '',
    last_seen_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_session_meta_user ON ai_session_meta(telegram_id);
