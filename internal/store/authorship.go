package store

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// VersionRef names a memory as it was at one version.
type VersionRef struct {
	MemoryID string
	Version  int
}

// Authorship summarises who wrote a memory's history up to a VersionRef.
type Authorship struct {
	// Latest is the newest recorded version that is not after the ref's,
	// and Count how many are recorded up to there. The history is complete
	// when both equal the ref's version.
	Latest, Count int
	// ByOthers reports whether any of those versions was made by someone
	// other than the user or one of the user's agents (deleted agents and
	// system actors count as others).
	ByOthers bool
}

// refArgs returns the memory ids of refs as query arguments, and the version
// wanted of each. Later versions are skipped while reading, so that the
// answer describes the memory the caller holds even if it changed since.
func refArgs(refs []VersionRef) (ids []any, upTo map[string]int) {
	upTo = make(map[string]int, len(refs))
	for _, r := range refs {
		ids = append(ids, r.MemoryID)
		upTo[r.MemoryID] = r.Version
	}
	return ids, upTo
}

// VersionAuthorship reports, in one query, who wrote the history of each
// referenced memory, relative to userID. Memories without any recorded
// version are absent from the result. Snapshots are not read.
func (q *Q) VersionAuthorship(ctx context.Context, refs []VersionRef, userID string) (map[string]Authorship, error) {
	out := make(map[string]Authorship, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	ids, upTo := refArgs(refs)
	rows, err := q.db.QueryContext(ctx, `SELECT memory_id, version,
		CASE WHEN (actor_type = 'user' AND actor_id = ?)
			OR (actor_type = 'agent' AND actor_id IN (SELECT id FROM agents WHERE user_id = ?)) THEN 0 ELSE 1 END
		FROM memory_versions WHERE memory_id IN (`+placeholders(len(ids))+`)`,
		append([]any{userID, userID}, ids...)...)
	if err != nil {
		return nil, mapErr(err, "memory version")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id              string
			version, others int
		)
		if err := rows.Scan(&id, &version, &others); err != nil {
			return nil, err
		}
		if version > upTo[id] {
			continue
		}
		a := out[id]
		a.Latest = max(a.Latest, version)
		a.Count++
		a.ByOthers = a.ByOthers || others != 0
		out[id] = a
	}
	return out, rows.Err()
}

// ListVersionsUpTo returns, in one query, the history of each referenced
// memory up to its version, oldest first.
func (q *Q) ListVersionsUpTo(ctx context.Context, refs []VersionRef) (map[string][]*domain.MemoryVersion, error) {
	out := make(map[string][]*domain.MemoryVersion, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	ids, upTo := refArgs(refs)
	rows, err := q.db.QueryContext(ctx, `SELECT `+versionCols+` FROM memory_versions
		WHERE memory_id IN (`+placeholders(len(ids))+`) ORDER BY memory_id, version`, ids...)
	if err != nil {
		return nil, mapErr(err, "memory version")
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		if v.Version <= upTo[v.MemoryID] {
			out[v.MemoryID] = append(out[v.MemoryID], v)
		}
	}
	return out, rows.Err()
}
