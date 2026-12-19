-- Migration 003: Per-law Web Push subscriptions (VAPID RFC 8292)

CREATE TABLE IF NOT EXISTS push_subscriptions (
    endpoint   TEXT PRIMARY KEY,
    p256dh     TEXT NOT NULL DEFAULT '',
    auth       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS push_law_follows (
    endpoint   TEXT NOT NULL REFERENCES push_subscriptions(endpoint) ON DELETE CASCADE,
    id_boe     TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (endpoint, id_boe)
);
CREATE INDEX IF NOT EXISTS idx_push_follows_norma ON push_law_follows(id_boe);
