-- Statistics (issue #21) and memory decay (issue #24). Builds only on the
-- core tables (memories, memory_versions, sessions, session_events,
-- injection_log). Query shapes and timings: internal/service/stats_bench_test.go.

-- When the memory was last injected (maintained from injection_items);
-- NULL = never injected (cleanup candidates).
ALTER TABLE memories ADD COLUMN last_injected_at TEXT;

-- Overview: counts by project/status/mode/kind/trust/injected read from the
-- index alone, in index order.
CREATE INDEX memories_stats ON memories(project_id, status, mode, kind, trust, last_injected_at IS NULL);
-- Writes per day and per agent within a time window.
CREATE INDEX memories_created ON memories(project_id, created_at, created_by_type, source_agent_id);
-- Decay: the last activity of a memory is the later of last_used_at and
-- updated_at (domain.Memory.LastActivity); stale counts and the demote job
-- range over this expression. Queries must spell it exactly like this.
CREATE INDEX memories_activity ON memories(project_id, status, mode, max(COALESCE(last_used_at, updated_at), updated_at), trust);

-- Memory changes per day, project and version op (create, update,
-- archive, ...), maintained from memory_versions: trends without scanning
-- the version history. Rows are never decremented (a purged memory's
-- history still happened).
CREATE TABLE memory_activity_days (
    day        TEXT NOT NULL, -- YYYY-MM-DD (UTC)
    project_id TEXT NOT NULL,
    op         TEXT NOT NULL,
    n          INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (project_id, day, op)
) WITHOUT ROWID;

CREATE TRIGGER memory_versions_activity AFTER INSERT ON memory_versions BEGIN
    INSERT INTO memory_activity_days (day, project_id, op, n)
    SELECT substr(new.created_at, 1, 10), m.project_id, new.op, 1 FROM memories m WHERE m.id = new.memory_id
    ON CONFLICT (project_id, day, op) DO UPDATE SET n = n + 1;
END;

INSERT INTO memory_activity_days (day, project_id, op, n)
SELECT substr(v.created_at, 1, 10), m.project_id, v.op, count(*)
FROM memory_versions v JOIN memories m ON m.id = v.memory_id
WHERE true
GROUP BY 1, 2, 3
ON CONFLICT (project_id, day, op) DO UPDATE SET n = n + excluded.n;

-- One row per memory per injection, exploded from injection_log.scores by
-- a trigger so that injection statistics are plain range scans (the
-- primary key clusters rows by project and time). hit_at is set when the
-- injected memory was used afterwards (triggers below and
-- store.MarkInjectionHits): the approximate "injection hit" of docs/api.md.
CREATE TABLE injection_items (
    project_id       TEXT NOT NULL,
    created_at       TEXT NOT NULL,
    injection_id     TEXT NOT NULL REFERENCES injection_log(id) ON DELETE CASCADE,
    memory_id        TEXT NOT NULL,
    session_id       TEXT,
    agent_id         TEXT,
    event            TEXT NOT NULL,
    mode             TEXT NOT NULL DEFAULT '',
    -- This memory's share of the injection, and the whole injection's
    -- tokens and budget (repeated on every item of the injection).
    tokens           INTEGER NOT NULL DEFAULT 0,
    injection_tokens INTEGER NOT NULL DEFAULT 0,
    budget           INTEGER NOT NULL DEFAULT 0,
    hit_at           TEXT,
    -- transcript | mcp
    hit_via          TEXT,
    PRIMARY KEY (project_id, created_at, injection_id, memory_id)
) WITHOUT ROWID;
CREATE INDEX injection_items_memory ON injection_items(memory_id, created_at);
-- Most injected memories per project (grouped in index order, covering).
CREATE INDEX injection_items_top ON injection_items(project_id, memory_id, created_at, tokens, hit_at);
CREATE INDEX injection_items_agent_open ON injection_items(agent_id, memory_id, created_at) WHERE hit_at IS NULL;
CREATE INDEX injection_items_session_open ON injection_items(session_id, created_at) WHERE hit_at IS NULL;

CREATE TRIGGER injection_log_items AFTER INSERT ON injection_log BEGIN
    INSERT OR IGNORE INTO injection_items
        (project_id, created_at, injection_id, memory_id, session_id, agent_id, event, mode, tokens, injection_tokens, budget)
    SELECT COALESCE(json_extract(j.value, '$.project_id'), ''), new.created_at, new.id, json_extract(j.value, '$.id'),
           new.session_id, new.agent_id, new.event, COALESCE(json_extract(j.value, '$.mode'), ''),
           COALESCE(json_extract(j.value, '$.tokens'), 0), new.tokens, COALESCE(json_extract(new.scores, '$.budget'), 0)
    FROM json_each(new.scores, '$.items') AS j
    WHERE json_extract(j.value, '$.id') IS NOT NULL;
END;

-- Per injection and project: the items of injection_items summed, so that
-- totals and daily series scan one row per injection instead of one per
-- memory. Maintained by the triggers on injection_items.
CREATE TABLE injection_projects (
    project_id       TEXT NOT NULL,
    created_at       TEXT NOT NULL,
    injection_id     TEXT NOT NULL REFERENCES injection_log(id) ON DELETE CASCADE,
    event            TEXT NOT NULL,
    items            INTEGER NOT NULL DEFAULT 0,
    tokens           INTEGER NOT NULL DEFAULT 0,
    hits             INTEGER NOT NULL DEFAULT 0,
    mcp_hits         INTEGER NOT NULL DEFAULT 0,
    injection_tokens INTEGER NOT NULL DEFAULT 0,
    budget           INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (project_id, created_at, injection_id)
) WITHOUT ROWID;
CREATE INDEX injection_projects_injection ON injection_projects(injection_id);

CREATE TRIGGER injection_items_rollup AFTER INSERT ON injection_items BEGIN
    UPDATE memories SET last_injected_at = new.created_at
    WHERE id = new.memory_id AND (last_injected_at IS NULL OR last_injected_at < new.created_at);
    INSERT INTO injection_projects (project_id, created_at, injection_id, event, items, tokens, injection_tokens, budget)
    VALUES (new.project_id, new.created_at, new.injection_id, new.event, 1, new.tokens, new.injection_tokens, new.budget)
    ON CONFLICT (project_id, created_at, injection_id) DO UPDATE SET items = items + 1, tokens = tokens + excluded.tokens;
END;

CREATE TRIGGER injection_items_hit AFTER UPDATE OF hit_at ON injection_items
WHEN old.hit_at IS NULL AND new.hit_at IS NOT NULL BEGIN
    UPDATE injection_projects SET hits = hits + 1, mcp_hits = mcp_hits + (new.hit_via = 'mcp')
    WHERE project_id = new.project_id AND created_at = new.created_at AND injection_id = new.injection_id;
END;

-- Transcript hit: a later assistant message or tool call/result of the same
-- session mentions the memory id (injected blocks are stripped from
-- transcripts before upload, so the injection itself never matches).
CREATE TRIGGER session_events_injection_hits AFTER INSERT ON session_events
WHEN new.role IN ('assistant', 'tool') BEGIN
    UPDATE injection_items SET hit_at = new.created_at, hit_via = 'transcript'
    WHERE session_id = new.session_id AND hit_at IS NULL AND created_at <= new.created_at
      AND instr(new.content_redacted, memory_id) > 0;
END;

-- Backfill from existing injections and fragments.
INSERT OR IGNORE INTO injection_items
    (project_id, created_at, injection_id, memory_id, session_id, agent_id, event, mode, tokens, injection_tokens, budget)
SELECT COALESCE(json_extract(j.value, '$.project_id'), ''), l.created_at, l.id, json_extract(j.value, '$.id'),
       l.session_id, l.agent_id, l.event, COALESCE(json_extract(j.value, '$.mode'), ''),
       COALESCE(json_extract(j.value, '$.tokens'), 0), l.tokens, COALESCE(json_extract(l.scores, '$.budget'), 0)
FROM injection_log AS l, json_each(l.scores, '$.items') AS j
WHERE json_valid(l.scores) AND json_extract(j.value, '$.id') IS NOT NULL;

UPDATE injection_items SET hit_via = 'transcript', hit_at = (
    SELECT min(e.created_at) FROM session_events e
    WHERE e.session_id = injection_items.session_id AND e.role IN ('assistant', 'tool')
      AND e.created_at >= injection_items.created_at AND instr(e.content_redacted, injection_items.memory_id) > 0)
WHERE session_id IS NOT NULL AND EXISTS (
    SELECT 1 FROM session_events e
    WHERE e.session_id = injection_items.session_id AND e.role IN ('assistant', 'tool')
      AND e.created_at >= injection_items.created_at AND instr(e.content_redacted, injection_items.memory_id) > 0);

-- Provider calls per day (LLM and embedding), flushed from in-process
-- counters (provider.Usage). Embedding input tokens are estimates
-- (internal/tokens); LLM tokens are what the provider reported.
CREATE TABLE provider_usage (
    day           TEXT NOT NULL,              -- YYYY-MM-DD (UTC)
    kind          TEXT NOT NULL,              -- llm | embedding
    provider      TEXT NOT NULL,
    model         TEXT NOT NULL,
    purpose       TEXT NOT NULL DEFAULT '',   -- extract | query | index | test | other
    calls         INTEGER NOT NULL DEFAULT 0,
    errors        INTEGER NOT NULL DEFAULT 0,
    items         INTEGER NOT NULL DEFAULT 0, -- texts embedded
    input_tokens  INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, kind, provider, model, purpose)
) WITHOUT ROWID;
