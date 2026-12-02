-- Client-side extraction leases (#45).
-- Tracks leased/completed/failed/expired extraction chunks so multiple local
-- workers do not duplicate work, and crashed workers' leases expire and can
-- be reclaimed.
-- Depends only on core tables sessions (0003) and agents (0002).

CREATE TABLE extraction_leases (
    id          TEXT PRIMARY KEY,
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    lease_token TEXT NOT NULL,
    from_seq    INTEGER NOT NULL,
    to_seq      INTEGER NOT NULL,
    chunk_at    TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('leased', 'completed', 'failed', 'expired')),
    attempts    INTEGER NOT NULL DEFAULT 1,
    claimed_at  TEXT NOT NULL,
    expires_at  TEXT NOT NULL,
    finished_at TEXT,
    last_error  TEXT NOT NULL DEFAULT ''
);

CREATE INDEX extraction_leases_session_status ON extraction_leases(session_id, status, expires_at);
CREATE INDEX extraction_leases_agent_status ON extraction_leases(agent_id, status, expires_at);
