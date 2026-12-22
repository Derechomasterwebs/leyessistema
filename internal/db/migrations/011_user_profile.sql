-- Account-synced user personalization profile (laws, related laws, topics, ambitos).
-- Automatically purged when the user deletes their account (ON DELETE CASCADE).

CREATE TABLE IF NOT EXISTS user_personalization (
    telegram_id  INTEGER PRIMARY KEY REFERENCES ai_users(telegram_id) ON DELETE CASCADE,
    profile_json TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);
