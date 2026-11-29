-- Vector index (internal/index): embedding spaces and memory vectors.

-- An embedding space is one (provider, model, dim). Exactly one space is
-- active (used for queries); a space being filled for a new model is
-- 'building' until a background rebuild completes and atomically activates
-- it, retiring the previous one. Retired vectors are kept until
-- `quipu reindex --prune`.
CREATE TABLE embedding_spaces (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    provider     TEXT NOT NULL,
    model        TEXT NOT NULL,
    dim          INTEGER NOT NULL CHECK (dim > 0),
    status       TEXT NOT NULL CHECK (status IN ('building', 'active', 'retired')),
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    activated_at TEXT,
    retired_at   TEXT,
    UNIQUE (provider, model, dim)
);
CREATE UNIQUE INDEX embedding_spaces_one_active ON embedding_spaces(status) WHERE status = 'active';

-- One vector per (space, memory): little-endian float32, L2-normalised.
-- content_hash is the memory's hash when embedded, so unchanged memories
-- are skipped on reindex. Rows go away with the memory (hard delete) or the
-- space (prune).
CREATE TABLE memory_embeddings (
    space_id     INTEGER NOT NULL REFERENCES embedding_spaces(id) ON DELETE CASCADE,
    memory_id    TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    project_id   TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    vector       BLOB NOT NULL,
    created_at   TEXT NOT NULL,
    PRIMARY KEY (space_id, memory_id)
) WITHOUT ROWID;
CREATE INDEX memory_embeddings_memory ON memory_embeddings(memory_id);
