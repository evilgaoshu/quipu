-- Review queue and audit log.

-- A proposed change that needs a human decision: agent edits to trust=human
-- memories, auto-captured memories in projects with auto_capture_review, etc.
-- For op = 'add' the memory row already exists with status = 'pending'.
CREATE TABLE reviews (
    id             TEXT PRIMARY KEY,
    project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id      TEXT REFERENCES memories(id) ON DELETE CASCADE,
    -- add | update | archive | delete | restore
    op             TEXT NOT NULL,
    -- The proposed field values, e.g. {"content": "...", "kind": "fact"}.
    proposed       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(proposed)),
    -- memories.version the proposal was made against (stale proposals can be detected).
    base_version   INTEGER,
    proposer_type  TEXT NOT NULL CHECK (proposer_type IN ('user', 'agent', 'system')),
    proposer_id    TEXT NOT NULL DEFAULT '',
    session_id     TEXT REFERENCES sessions(id) ON DELETE SET NULL,
    reason         TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'approved', 'rejected', 'superseded')),
    decided_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
    decided_at     TEXT,
    decision_note  TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL
);
CREATE INDEX reviews_project_status ON reviews(project_id, status, created_at);
CREATE INDEX reviews_memory ON reviews(memory_id) WHERE memory_id IS NOT NULL;

-- Append-only audit trail. Hard deletes leave a row here without content.
CREATE TABLE audit_log (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_type  TEXT NOT NULL CHECK (actor_type IN ('user', 'agent', 'system')),
    actor_id    TEXT NOT NULL DEFAULT '',
    action      TEXT NOT NULL,
    target_type TEXT NOT NULL DEFAULT '',
    target_id   TEXT NOT NULL DEFAULT '',
    project_id  TEXT,
    meta        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(meta)),
    created_at  TEXT NOT NULL
);
CREATE INDEX audit_log_created ON audit_log(created_at);
CREATE INDEX audit_log_target ON audit_log(target_type, target_id);
CREATE INDEX audit_log_actor ON audit_log(actor_type, actor_id, created_at);
