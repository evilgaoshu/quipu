-- OAuth 2.1 authorization server for MCP clients (issue #29, internal/oauth).
-- Only SHA-256 hashes of authorization codes, access tokens, refresh tokens
-- and client secrets are stored. Depends on the core range only (users,
-- agents).

-- Registered clients: dynamically registered (RFC 7591), discovered from a
-- Client ID Metadata Document (id is the document URL) or built in.
CREATE TABLE oauth_clients (
    id                         TEXT PRIMARY KEY,
    kind                       TEXT NOT NULL CHECK (kind IN ('builtin', 'dynamic', 'metadata_document')),
    name                       TEXT NOT NULL DEFAULT '',
    client_uri                 TEXT NOT NULL DEFAULT '',
    redirect_uris              TEXT NOT NULL DEFAULT '[]', -- JSON array
    grant_types                TEXT NOT NULL DEFAULT '[]', -- JSON array
    token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none',
    secret_hash                TEXT,
    software_id                TEXT NOT NULL DEFAULT '',
    software_version           TEXT NOT NULL DEFAULT '',
    created_ip                 TEXT NOT NULL DEFAULT '',
    created_at                 TEXT NOT NULL,
    updated_at                 TEXT NOT NULL
);

-- The `quipu login` command-line client: public, loopback redirects only.
INSERT INTO oauth_clients (id, kind, name, redirect_uris, grant_types, token_endpoint_auth_method, created_at, updated_at)
VALUES ('quipu-cli', 'builtin', 'Quipu command line (quipu login)', '["http://127.0.0.1/callback"]',
        '["authorization_code","refresh_token"]', 'none', '2026-11-30T00:00:00.000Z', '2026-11-30T00:00:00.000Z');

-- A user's consent: client -> agent with a scope (the permission bits the
-- tokens may use, intersected with the agent's grants and the user's role).
CREATE TABLE oauth_grants (
    id           TEXT PRIMARY KEY,
    client_id    TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id     TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    scope        TEXT NOT NULL DEFAULT '',
    resource     TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    last_used_at TEXT,
    key_issued_at TEXT,
    revoked_at   TEXT
);
CREATE INDEX oauth_grants_agent ON oauth_grants(agent_id);
CREATE INDEX oauth_grants_client ON oauth_grants(client_id);

-- Authorization codes: single use, short-lived. family_id is set when the
-- code is redeemed, so that a replayed code revokes the tokens it produced.
CREATE TABLE oauth_codes (
    code_hash      TEXT PRIMARY KEY CHECK (length(code_hash) = 64),
    grant_id       TEXT NOT NULL REFERENCES oauth_grants(id) ON DELETE CASCADE,
    client_id      TEXT NOT NULL,
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    resource       TEXT NOT NULL,
    scope          TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,
    expires_at     TEXT NOT NULL,
    used_at        TEXT,
    family_id      TEXT
);
CREATE INDEX oauth_codes_expires ON oauth_codes(expires_at);

-- Access and refresh tokens. A family is the chain of tokens issued from one
-- authorization code through refresh-token rotation; reusing a rotated
-- refresh token revokes the whole family.
CREATE TABLE oauth_tokens (
    id         TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64),
    kind       TEXT NOT NULL CHECK (kind IN ('access', 'refresh')),
    grant_id   TEXT NOT NULL REFERENCES oauth_grants(id) ON DELETE CASCADE,
    family_id  TEXT NOT NULL,
    client_id  TEXT NOT NULL,
    resource   TEXT NOT NULL,
    scope      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT,
    revoked_at TEXT
);
CREATE INDEX oauth_tokens_family ON oauth_tokens(family_id);
CREATE INDEX oauth_tokens_grant ON oauth_tokens(grant_id);
CREATE INDEX oauth_tokens_expires ON oauth_tokens(expires_at);
