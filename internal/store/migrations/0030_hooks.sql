-- Hooks, injection and extraction (internal/capture, internal/inject,
-- internal/extract). Builds on the sessions, session_events and
-- injection_log tables of 0003.

-- The projects a harness session is bound to (binding rules, resolved when
-- the session is first seen and whenever its repo/cwd changes): project_id
-- receives repository knowledge, personal_project_id user preferences.
ALTER TABLE sessions ADD COLUMN project_id TEXT REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE sessions ADD COLUMN personal_project_id TEXT REFERENCES projects(id) ON DELETE SET NULL;
-- Last time an extraction job finished for this session.
ALTER TABLE sessions ADD COLUMN last_extracted_at TEXT;

CREATE INDEX sessions_agent_seen ON sessions(agent_id, last_seen_at);
CREATE INDEX sessions_open ON sessions(ended_at, last_seen_at);

-- One row per extraction job run: what was read, what the LLM proposed,
-- what the policy engine did with it, and what it cost.
CREATE TABLE extraction_runs (
    id            TEXT PRIMARY KEY,
    session_id    TEXT REFERENCES sessions(id) ON DELETE CASCADE,
    agent_id      TEXT REFERENCES agents(id) ON DELETE SET NULL,
    -- ok | failed | skipped (no LLM, extraction off, nothing to read)
    status        TEXT NOT NULL CHECK (status IN ('ok', 'failed', 'skipped')),
    from_seq      INTEGER NOT NULL DEFAULT 0,
    to_seq        INTEGER NOT NULL DEFAULT 0,
    chunks        INTEGER NOT NULL DEFAULT 0,
    llm_calls     INTEGER NOT NULL DEFAULT 0,
    model         TEXT NOT NULL DEFAULT '',
    input_tokens  INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    proposed      INTEGER NOT NULL DEFAULT 0,
    -- [{"op","action":"created|pending_review|duplicate|update_proposed|skipped|...","memory_id","review_id","content","reason"}]
    results       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(results)),
    error         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
);
CREATE INDEX extraction_runs_session ON extraction_runs(session_id, created_at);
CREATE INDEX extraction_runs_created ON extraction_runs(created_at);
