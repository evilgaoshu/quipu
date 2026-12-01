-- v1.1 admin security (#63): per-session two-factor indicator and step-up
-- re-authentication timestamp. Depends only on the core schema (users, 0001).

CREATE TABLE web_session_security (
    session_id TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mfa_used   INTEGER NOT NULL DEFAULT 0 CHECK (mfa_used IN (0, 1)),
    reauth_at  TEXT
);
CREATE INDEX web_session_security_user ON web_session_security(user_id);
