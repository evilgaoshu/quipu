-- v1.1 admin security (#61, #62): TOTP two-factor authentication with
-- one-time recovery codes, forced password change, and instance-wide
-- security settings. Depends only on the core schema (users, 0001).

-- 1 when the password was set by someone else (quipu init from the
-- environment or standard input, an administrator) and must be changed at
-- the next Web sign-in. Existing users are unaffected (default 0).
ALTER TABLE users ADD COLUMN must_change_password INTEGER NOT NULL DEFAULT 0
    CHECK (must_change_password IN (0, 1));

-- One TOTP authenticator (RFC 6238: SHA-1, 6 digits, 30 s) per user.
CREATE TABLE user_totp (
    user_id      TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    -- base64 of the secret sealed (AES-256-GCM) with the instance master key
    -- (secret.key / QUIPU_SECRET_KEY), bound to the user id.
    secret_enc   TEXT NOT NULL CHECK (length(secret_enc) > 0),
    -- NULL while the enrolment waits for its first code.
    confirmed_at TEXT,
    -- The last accepted time step: a code is accepted only for a later step,
    -- so it cannot be replayed within its validity window.
    last_step    INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);

-- One-time recovery codes (only the SHA-256 of user id + code is stored).
CREATE TABLE user_recovery_codes (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash  TEXT NOT NULL CHECK (length(code_hash) = 64),
    created_at TEXT NOT NULL,
    used_at    TEXT,
    PRIMARY KEY (user_id, code_hash)
);

-- Instance-wide settings changed at runtime by administrators
-- (key -> JSON value), e.g. security.require_2fa.
CREATE TABLE instance_settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL CHECK (json_valid(value)),
    updated_at TEXT NOT NULL
);
