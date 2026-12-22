-- Private per-article notes and text highlights synced per Telegram user.

CREATE TABLE IF NOT EXISTS user_notes (
    telegram_id INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    id_boe      TEXT NOT NULL,
    art_slug    TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    updated_at  TEXT NOT NULL,
    PRIMARY KEY (telegram_id, id_boe, art_slug)
);
CREATE INDEX IF NOT EXISTS idx_user_notes_boe ON user_notes(telegram_id, id_boe);

CREATE TABLE IF NOT EXISTS user_highlights (
    telegram_id INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    id          TEXT NOT NULL,
    id_boe      TEXT NOT NULL,
    art_slug    TEXT NOT NULL,
    quote       TEXT NOT NULL,
    color       TEXT NOT NULL DEFAULT 'yellow',
    created_at  TEXT NOT NULL,
    PRIMARY KEY (telegram_id, id)
);
CREATE INDEX IF NOT EXISTS idx_user_highlights_boe ON user_highlights(telegram_id, id_boe);
