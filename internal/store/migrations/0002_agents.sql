-- Agents (client identities owned by a user), their API keys, and grants.

CREATE TABLE agents (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    harness     TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    disabled_at TEXT,
    UNIQUE (user_id, name)
);

-- API keys look like qp_<base62>. Only a display prefix and the SHA-256 hash
-- (lowercase hex) of the full key are stored; the plaintext is shown once.
CREATE TABLE api_keys (
    id           TEXT PRIMARY KEY,
    agent_id     TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    name         TEXT NOT NULL DEFAULT '',
    prefix       TEXT NOT NULL,
    key_hash     TEXT NOT NULL UNIQUE CHECK (length(key_hash) = 64),
    created_at   TEXT NOT NULL,
    last_used_at TEXT,
    expires_at   TEXT,
    revoked_at   TEXT
);
CREATE INDEX api_keys_agent ON api_keys(agent_id);

-- perms is a JSON array drawn from read, inject, write, update, delete.
-- Effective permission = grant ∩ the owner's role ceiling on the project
-- (see internal/authz); a grant alone never confers access.
CREATE TABLE grants (
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    perms      TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(perms) AND json_type(perms) = 'array'),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (agent_id, project_id)
);
CREATE INDEX grants_project ON grants(project_id);
