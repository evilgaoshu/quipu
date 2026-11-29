-- Memories, their version history, and the FTS5 keyword index.

CREATE TABLE memories (
    -- Stable integer key for the FTS5 external-content table. An explicit
    -- INTEGER PRIMARY KEY is required: implicit rowids may change on VACUUM.
    seq               INTEGER PRIMARY KEY,
    id                TEXT NOT NULL UNIQUE,
    project_id        TEXT NOT NULL REFERENCES projects(id) ON DELETE RESTRICT,
    content           TEXT NOT NULL CHECK (length(content) BETWEEN 1 AND 4000),
    -- content segmented for FTS (CJK runs as overlapping bigrams, see
    -- internal/textseg). Always written by the store together with content.
    content_fts       TEXT NOT NULL,
    -- SHA-256 (hex) of the normalised content; exact-duplicate detection and import.
    content_hash      TEXT NOT NULL,
    -- fact | preference | decision | procedure | note (validated in Go so that
    -- adding a kind does not require a table rebuild).
    kind              TEXT NOT NULL,
    mode              TEXT NOT NULL DEFAULT 'auto' CHECK (mode IN ('pinned', 'auto', 'manual')),
    status            TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'pending', 'archived', 'deleted')),
    trust             TEXT NOT NULL CHECK (trust IN ('human', 'agent')),
    -- {"repos": [...], "paths": [glob...], "tags": [...]}
    scope             TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(scope)),

    -- Provenance.
    source_agent_id   TEXT REFERENCES agents(id) ON DELETE SET NULL,
    source_session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL,
    source_harness    TEXT NOT NULL DEFAULT '',
    source_repo       TEXT NOT NULL DEFAULT '',
    source_branch     TEXT NOT NULL DEFAULT '',
    source_cwd        TEXT NOT NULL DEFAULT '',
    source_excerpt    TEXT NOT NULL DEFAULT '',
    created_by_type   TEXT NOT NULL CHECK (created_by_type IN ('user', 'agent', 'system')),
    created_by_id     TEXT NOT NULL DEFAULT '',

    version           INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    use_count         INTEGER NOT NULL DEFAULT 0,
    last_used_at      TEXT,
    expires_at        TEXT,
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    -- Set when status becomes 'deleted' (soft delete); cleared on restore.
    deleted_at        TEXT
);
CREATE INDEX memories_project_status ON memories(project_id, status, mode);
CREATE INDEX memories_status_updated ON memories(status, updated_at);
CREATE INDEX memories_source_agent ON memories(source_agent_id) WHERE source_agent_id IS NOT NULL;
CREATE INDEX memories_source_repo ON memories(source_repo) WHERE source_repo <> '';
CREATE INDEX memories_content_hash ON memories(project_id, content_hash);
CREATE INDEX memories_expires ON memories(expires_at) WHERE expires_at IS NOT NULL;

-- Full snapshot of a memory after each change. Never updated, only appended;
-- removed only by an explicit human hard delete (ON DELETE CASCADE).
CREATE TABLE memory_versions (
    id         TEXT PRIMARY KEY,
    memory_id  TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    version    INTEGER NOT NULL,
    -- create | update | archive | restore | delete | approve ... (validated in Go)
    op         TEXT NOT NULL,
    snapshot   TEXT NOT NULL CHECK (json_valid(snapshot)),
    actor_type TEXT NOT NULL CHECK (actor_type IN ('user', 'agent', 'system')),
    actor_id   TEXT NOT NULL DEFAULT '',
    reason     TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE (memory_id, version)
);

-- Keyword index over content_fts (external content: the text lives only in
-- memories). unicode61 splits on non-alphanumerics; CJK text is pre-split
-- into bigrams by the application, and queries must be segmented the same
-- way (textseg.MatchQuery, terms AND-ed). Soft-deleted and archived rows
-- stay indexed: search always joins memories and filters on status.
CREATE VIRTUAL TABLE memories_fts USING fts5(
    content_fts,
    content = 'memories',
    content_rowid = 'seq',
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER memories_fts_ai AFTER INSERT ON memories BEGIN
    INSERT INTO memories_fts(rowid, content_fts) VALUES (new.seq, new.content_fts);
END;

CREATE TRIGGER memories_fts_ad AFTER DELETE ON memories BEGIN
    INSERT INTO memories_fts(memories_fts, rowid, content_fts) VALUES ('delete', old.seq, old.content_fts);
END;

CREATE TRIGGER memories_fts_au AFTER UPDATE OF content_fts ON memories
WHEN old.content_fts IS NOT new.content_fts BEGIN
    INSERT INTO memories_fts(memories_fts, rowid, content_fts) VALUES ('delete', old.seq, old.content_fts);
    INSERT INTO memories_fts(rowid, content_fts) VALUES (new.seq, new.content_fts);
END;
