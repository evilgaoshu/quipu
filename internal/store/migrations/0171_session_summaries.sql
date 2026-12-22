-- Session summaries (#103, docs/design-layered-memory.md §3.1, §3.2, §6).
-- Depends only on core tables sessions (0003), users (0001), and projects (0001).

CREATE TABLE session_summaries (
    -- Stable integer key for the FTS5 external-content table. An explicit
    -- INTEGER PRIMARY KEY is required: implicit rowids may change on VACUUM.
    seq            INTEGER PRIMARY KEY,
    session_id     TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    project_id     TEXT REFERENCES projects(id) ON DELETE SET NULL,
    -- Repository of the session when the summary was first stored, never
    -- changed afterwards: later hooks overwrite sessions.repo, so it cannot say
    -- where a summary came from. Empty when the session had reported none.
    repo           TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'unknown' CHECK (status IN ('done', 'partial', 'abandoned', 'unknown')),
    body           TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(body) AND json_type(body) = 'object'),
    -- Searchable text (title, goal, outcome, decisions, pitfalls, files,
    -- open_items, keywords) segmented with internal/textseg.SegmentForFTS.
    search_fts     TEXT NOT NULL DEFAULT '',
    -- from_seq and through_seq are session_events.seq numbers, both inclusive.
    -- (sessions.extracted_seq is the same numbering: extraction reads the events
    -- after it.) from_seq is the first event of the first chunk whose summary
    -- was stored, set on insert and never changed. Events are numbered from 1,
    -- so 1 means nothing before it was skipped, and a larger value means events
    -- 1..from_seq-1 are not reflected, e.g. summaries were turned on mid-session
    -- or the first summary call failed. 0 means unknown.
    -- It says nothing about gaps after from_seq: a later chunk whose summary
    -- failed is not recorded. Numbering restarts at 1 if retention removes every
    -- event of a session before any was extracted.
    from_seq       INTEGER NOT NULL DEFAULT 0,
    -- Highest session_events.seq reflected by this summary.
    through_seq    INTEGER NOT NULL DEFAULT 0,
    model          TEXT NOT NULL DEFAULT '',
    prompt_version TEXT NOT NULL DEFAULT '',
    -- 1 when other agents of the same user may read this summary if granted the
    -- project's sessions permission. Only sessions whose every repository and
    -- directory matched a binding of their one project qualify.
    shared         INTEGER NOT NULL DEFAULT 0 CHECK (shared IN (0, 1)),
    -- JSON array of internal/poison rule IDs triggered by this summary.
    poison_flags   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(poison_flags) AND json_type(poison_flags) = 'array'),
    -- Timestamp when the owning user confirmed a flagged summary. Always left
    -- NULL by automatic extraction.
    confirmed_at   TEXT,
    -- Timestamp of the last human edit; automatic extraction never overwrites
    -- a summary while edited_at is non-NULL.
    edited_at      TEXT,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);

CREATE INDEX session_summaries_user_updated ON session_summaries(user_id, updated_at);
CREATE INDEX session_summaries_project_updated ON session_summaries(project_id, updated_at) WHERE project_id IS NOT NULL;
CREATE INDEX session_summaries_updated ON session_summaries(updated_at);

-- Keyword index over search_fts (external content: text lives only in
-- session_summaries). Mirrors memories_fts in 0004_memories.sql.
CREATE VIRTUAL TABLE session_summaries_fts USING fts5(
    search_fts,
    content = 'session_summaries',
    content_rowid = 'seq',
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER session_summaries_fts_ai AFTER INSERT ON session_summaries BEGIN
    INSERT INTO session_summaries_fts(rowid, search_fts) VALUES (new.seq, new.search_fts);
END;

CREATE TRIGGER session_summaries_fts_ad AFTER DELETE ON session_summaries BEGIN
    INSERT INTO session_summaries_fts(session_summaries_fts, rowid, search_fts) VALUES ('delete', old.seq, old.search_fts);
END;

CREATE TRIGGER session_summaries_fts_au AFTER UPDATE OF search_fts ON session_summaries
WHEN old.search_fts IS NOT new.search_fts BEGIN
    INSERT INTO session_summaries_fts(session_summaries_fts, rowid, search_fts) VALUES ('delete', old.seq, old.search_fts);
    INSERT INTO session_summaries_fts(rowid, search_fts) VALUES (new.seq, new.search_fts);
END;
