-- Team features (v0.2): invitations, memory promotion links and audit log
-- indexes for the audit API. Depends only on the core schema (0001–0009).

-- One-time invitation codes. Only the SHA-256 (hex) of the code is stored;
-- the plaintext is shown once to the inviter. An invitation is consumed by
-- the first user who accepts it.
CREATE TABLE team_invites (
    id          TEXT PRIMARY KEY,
    team_id     TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    code_hash   TEXT NOT NULL UNIQUE CHECK (length(code_hash) = 64),
    -- Display prefix of the code (not secret), e.g. "qi_AbCd1234".
    prefix      TEXT NOT NULL,
    role        TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member', 'viewer')),
    note        TEXT NOT NULL DEFAULT '',
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  TEXT NOT NULL,
    expires_at  TEXT NOT NULL,
    accepted_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    accepted_at TEXT,
    revoked_at  TEXT
);
CREATE INDEX team_invites_team ON team_invites(team_id, created_at);

-- A personal (or other) memory copied into a team project. The copy is a new
-- memory with its own history; this row links it to its origin. The source
-- may later be hard-deleted, so it is not a foreign key; the copy is.
CREATE TABLE memory_promotions (
    target_memory_id  TEXT PRIMARY KEY REFERENCES memories(id) ON DELETE CASCADE,
    target_project_id TEXT NOT NULL,
    source_memory_id  TEXT NOT NULL,
    source_project_id TEXT NOT NULL,
    actor_type        TEXT NOT NULL CHECK (actor_type IN ('user', 'agent', 'system')),
    actor_id          TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL
);
CREATE INDEX memory_promotions_source ON memory_promotions(source_memory_id);

-- Audit API filters (GET /v1/audit).
CREATE INDEX audit_log_project ON audit_log(project_id, id) WHERE project_id IS NOT NULL;
CREATE INDEX audit_log_action ON audit_log(action, id);
