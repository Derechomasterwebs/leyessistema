-- AI Chat users (Telegram Login Widget + approval workflow), sessions, and daily usage quotas.

CREATE TABLE IF NOT EXISTS ai_users (
    telegram_id    INTEGER PRIMARY KEY,
    username       TEXT NOT NULL DEFAULT '',
    first_name     TEXT NOT NULL DEFAULT '',
    last_name      TEXT NOT NULL DEFAULT '',
    photo_url      TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'pending', -- pending | approved | rejected | revoked
    is_approver    INTEGER NOT NULL DEFAULT 0,      -- 1 = can approve/reject/revoke AI users via Telegram bot (NEVER /admin)
    daily_limit    INTEGER NOT NULL DEFAULT 0,      -- 0 = use global default
    request_note   TEXT NOT NULL DEFAULT '',
    last_ip        TEXT NOT NULL DEFAULT '',
    user_agent     TEXT NOT NULL DEFAULT '',
    approved_by    INTEGER NOT NULL DEFAULT 0,
    approved_by_label TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL,
    last_login_at  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_ai_users_status ON ai_users(status);
CREATE INDEX IF NOT EXISTS idx_ai_users_approver ON ai_users(is_approver);

CREATE TABLE IF NOT EXISTS ai_sessions (
    token_hash   TEXT PRIMARY KEY,
    telegram_id  INTEGER NOT NULL REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    last_used_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ai_sessions_user ON ai_sessions(telegram_id);
CREATE INDEX IF NOT EXISTS idx_ai_sessions_expires ON ai_sessions(expires_at);

CREATE TABLE IF NOT EXISTS ai_usage (
    telegram_id    INTEGER NOT NULL,
    fecha_utc      TEXT NOT NULL,
    requests_count INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (telegram_id, fecha_utc)
);
CREATE INDEX IF NOT EXISTS idx_ai_usage_fecha ON ai_usage(fecha_utc);
