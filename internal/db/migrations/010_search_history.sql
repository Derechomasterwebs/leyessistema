-- Account-synced search history with 180-day retention.
-- Automatically purged when the user deletes their account (ON DELETE CASCADE).

CREATE TABLE IF NOT EXISTS user_search_history (
    telegram_id INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    query       TEXT NOT NULL,
    searched_at TEXT NOT NULL,
    PRIMARY KEY (telegram_id, query)
);

CREATE INDEX IF NOT EXISTS idx_user_search_history_time
    ON user_search_history(telegram_id, searched_at DESC);
