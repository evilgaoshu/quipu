-- Skill invocations extracted from harness transcripts (#102).
-- Depends only on the core schema (sessions, 0003).

CREATE TABLE session_skills (
    session_id    TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    trigger       TEXT NOT NULL CHECK (trigger IN ('user', 'agent')),
    args_redacted TEXT NOT NULL DEFAULT '',
    snapshot_hash TEXT,
    uses          INTEGER NOT NULL DEFAULT 1 CHECK (uses > 0),
    first_at      TEXT NOT NULL,
    last_at       TEXT NOT NULL,
    PRIMARY KEY (session_id, name, trigger)
);
CREATE INDEX session_skills_name ON session_skills(name, last_at);
