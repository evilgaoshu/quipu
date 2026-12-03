-- One-time loopback login tickets issued by `quipu open`.
-- Only the SHA-256 hash of the raw ticket is stored. Tickets have a short TTL
-- (at most 60 seconds) and are atomically marked used_at on first redemption.
-- Depends only on the core schema (users, 0001).

CREATE TABLE local_login_tickets (
    token_hash TEXT PRIMARY KEY CHECK (length(token_hash) = 64),
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT
);
CREATE INDEX local_login_tickets_expires ON local_login_tickets(expires_at);
CREATE INDEX local_login_tickets_user ON local_login_tickets(user_id);
