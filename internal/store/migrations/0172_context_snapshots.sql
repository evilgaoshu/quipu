-- Repository rule file snapshots per user and per-session references (#107).
-- Deduplication is strictly scoped to (user_id, hash) so one user cannot
-- probe whether another user already stored a given content hash.
-- Depends only on the core schema (users, 0001; sessions, 0003).

CREATE TABLE context_snapshots (
    user_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    hash             TEXT NOT NULL CHECK (length(hash) = 64),
    kind             TEXT NOT NULL DEFAULT 'rule',
    content_redacted TEXT NOT NULL,
    created_at       TEXT NOT NULL,
    PRIMARY KEY (user_id, hash)
);

CREATE TABLE session_context (
    session_id    TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    path          TEXT NOT NULL,
    snapshot_hash TEXT NOT NULL CHECK (length(snapshot_hash) = 64),
    seen_at       TEXT NOT NULL,
    PRIMARY KEY (session_id, path)
);
CREATE INDEX session_context_hash ON session_context(snapshot_hash);
