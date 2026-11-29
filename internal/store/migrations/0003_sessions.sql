-- Harness sessions (Claude Code, Codex, ...), their reported transcript
-- fragments, and the injection log. Filled in by the hooks milestone.

CREATE TABLE sessions (
    id                TEXT PRIMARY KEY,
    agent_id          TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    harness           TEXT NOT NULL DEFAULT '',
    -- The harness's own session identifier (e.g. Claude Code session_id).
    external_id       TEXT NOT NULL,
    repo              TEXT NOT NULL DEFAULT '',
    branch            TEXT NOT NULL DEFAULT '',
    cwd               TEXT NOT NULL DEFAULT '',
    meta              TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(meta)),
    started_at        TEXT NOT NULL,
    last_seen_at      TEXT NOT NULL,
    ended_at          TEXT,
    -- Byte/line offset into the harness transcript already reported.
    last_event_offset INTEGER NOT NULL DEFAULT 0,
    -- Highest session_events.seq already processed by extraction.
    extracted_seq     INTEGER NOT NULL DEFAULT 0,
    UNIQUE (agent_id, harness, external_id)
);
CREATE INDEX sessions_started ON sessions(started_at);

-- Redacted transcript fragments. Retention is configurable (default 7 days).
CREATE TABLE session_events (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    seq              INTEGER NOT NULL,
    role             TEXT NOT NULL DEFAULT '',
    content_redacted TEXT NOT NULL,
    tokens           INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT NOT NULL,
    UNIQUE (session_id, seq)
);
CREATE INDEX session_events_created ON session_events(created_at);

-- One row per injection (SessionStart, UserPromptSubmit, ...).
CREATE TABLE injection_log (
    id         TEXT PRIMARY KEY,
    session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL,
    agent_id   TEXT REFERENCES agents(id) ON DELETE SET NULL,
    event      TEXT NOT NULL,
    query      TEXT NOT NULL DEFAULT '',
    memory_ids TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(memory_ids)),
    scores     TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(scores)),
    tokens     INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);
CREATE INDEX injection_log_session ON injection_log(session_id, created_at);
CREATE INDEX injection_log_created ON injection_log(created_at);
