-- Background job queue (outbox) and provider configuration overrides.

-- Jobs are written in the same transaction as the change that needs them
-- (outbox pattern) and executed by the in-process worker (internal/jobs).
CREATE TABLE jobs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    -- e.g. index_memory, extract_session, reindex_all (owned by internal/jobs)
    type         TEXT NOT NULL,
    payload      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload)),
    status       TEXT NOT NULL DEFAULT 'queued'
                 CHECK (status IN ('queued', 'running', 'done', 'failed', 'cancelled')),
    priority     INTEGER NOT NULL DEFAULT 0,
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    run_after    TEXT NOT NULL,
    -- Optional coalescing key: at most one queued/running job per key.
    dedupe_key   TEXT,
    locked_by    TEXT,
    locked_at    TEXT,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    finished_at  TEXT
);
CREATE INDEX jobs_ready ON jobs(status, run_after, priority);
CREATE UNIQUE INDEX jobs_dedupe ON jobs(dedupe_key)
    WHERE dedupe_key IS NOT NULL AND status IN ('queued', 'running');

-- Provider settings edited from the Web UI. When present (is_default = 1 for a
-- kind), they take precedence over config.toml. api_key_enc is encrypted with
-- the instance master key; the plaintext is never stored.
CREATE TABLE provider_configs (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('llm', 'embedding')),
    name        TEXT NOT NULL,
    provider    TEXT NOT NULL CHECK (provider IN ('openai', 'gemini')),
    base_url    TEXT NOT NULL DEFAULT '',
    model       TEXT NOT NULL DEFAULT '',
    dim         INTEGER NOT NULL DEFAULT 0,
    api_key_enc BLOB,
    params      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params)),
    is_default  INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    UNIQUE (kind, name)
);
CREATE UNIQUE INDEX provider_configs_default ON provider_configs(kind) WHERE is_default = 1;
