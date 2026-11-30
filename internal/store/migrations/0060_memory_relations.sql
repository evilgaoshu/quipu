-- Lightweight relations between memories (issue #25, design §4.4).
--
-- type (validated in Go so that adding a type needs no table rebuild):
--   supersedes   from replaces to: to is no longer injected and is ranked
--                down in search, as long as from is active or archived;
--   related      informational link;
--   contradicts  the two disagree and a person should look at them.
-- A relation is directed (from -> to); related/contradicts are read in both
-- directions. Relations go away with either memory (hard delete).
CREATE TABLE memory_relations (
    from_id         TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    to_id           TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    type            TEXT NOT NULL,
    created_by_type TEXT NOT NULL CHECK (created_by_type IN ('user', 'agent', 'system')),
    created_by_id   TEXT NOT NULL DEFAULT '',
    note            TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    PRIMARY KEY (from_id, to_id, type),
    CHECK (from_id <> to_id)
) WITHOUT ROWID;
CREATE INDEX memory_relations_to ON memory_relations(to_id, type);
