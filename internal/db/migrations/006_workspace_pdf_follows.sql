-- Universal user workspace: synced browser-like tabs, internal bookmarks, and Telegram law follows.
-- Reuses ai_users / ai_sessions (Telegram Login Widget). AI chat approval gate stays unchanged.

CREATE TABLE IF NOT EXISTS user_workspace_tabs (
    telegram_id INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    tab_id      TEXT NOT NULL,
    url         TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    id_boe      TEXT NOT NULL DEFAULT '',
    bloque      TEXT NOT NULL DEFAULT '',
    art_slug    TEXT NOT NULL DEFAULT '',
    fecha       TEXT NOT NULL DEFAULT '',
    scroll_y    INTEGER NOT NULL DEFAULT 0,
    sort_order  INTEGER NOT NULL DEFAULT 0,
    is_active   INTEGER NOT NULL DEFAULT 0,
    updated_at  TEXT NOT NULL,
    PRIMARY KEY (telegram_id, tab_id)
);
CREATE INDEX IF NOT EXISTS idx_user_tabs_order ON user_workspace_tabs(telegram_id, sort_order);

CREATE TABLE IF NOT EXISTS user_bookmarks (
    telegram_id INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    id          TEXT NOT NULL,
    url         TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    id_boe      TEXT NOT NULL DEFAULT '',
    bloque      TEXT NOT NULL DEFAULT '',
    art_slug    TEXT NOT NULL DEFAULT '',
    fecha       TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    folder      TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    PRIMARY KEY (telegram_id, id)
);
CREATE INDEX IF NOT EXISTS idx_user_bookmarks_created ON user_bookmarks(telegram_id, created_at DESC);

CREATE TABLE IF NOT EXISTS user_law_follows (
    telegram_id INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    id_boe      TEXT NOT NULL,
    titulo      TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    PRIMARY KEY (telegram_id, id_boe)
);
CREATE INDEX IF NOT EXISTS idx_user_law_follows_boe ON user_law_follows(id_boe);
