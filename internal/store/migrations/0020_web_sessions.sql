-- Web UI login sessions (cookie quipu_session). Only the SHA-256 hash of the
-- random session token is stored. csrf_token is bound to the session and must
-- accompany every cookie-authenticated non-GET request (X-CSRF-Token).
-- Harness sessions live in the unrelated `sessions` table (0003).

CREATE TABLE web_sessions (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64),
    csrf_token   TEXT NOT NULL CHECK (length(csrf_token) >= 32),
    user_agent   TEXT NOT NULL DEFAULT '',
    ip           TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    -- Sliding idle expiry, never later than created_at + the absolute lifetime.
    expires_at   TEXT NOT NULL
);
CREATE INDEX web_sessions_user ON web_sessions(user_id);
CREATE INDEX web_sessions_expires ON web_sessions(expires_at);
