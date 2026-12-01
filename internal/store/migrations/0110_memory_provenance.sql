-- Memory provenance (#47): git commit SHA on sessions and memories, and
-- retention expiry timestamp for session-backed excerpts.
-- Depends only on core tables sessions (0003) and memories (0004).

ALTER TABLE sessions ADD COLUMN commit_sha TEXT NOT NULL DEFAULT '';

ALTER TABLE memories ADD COLUMN source_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN source_excerpt_expires_at TEXT;

CREATE INDEX memories_source_session
    ON memories(source_session_id) WHERE source_session_id IS NOT NULL;
CREATE INDEX memories_excerpt_expires
    ON memories(source_excerpt_expires_at)
    WHERE source_excerpt <> '' AND source_excerpt_expires_at IS NOT NULL;
