package store

import (
	"context"
	"database/sql"
)

// DemoTourIDs holds representative seeded resource IDs for the public demo
// Guided Tour. Empty strings mean no matching seeded record was found.
type DemoTourIDs struct {
	InjectionSessionID string
	ReviewID           string
	MemoryID           string
}

// DemoTourResources returns real seeded resource IDs visible to userID:
//   - InjectionSessionID: a harness session belonging to one of userID's agents
//     that has injection_log entries (preferring sessions with non-empty
//     injected memories, then most recently seen).
//   - ReviewID: a pending review in reviewableProjectIDs (preferring an update
//     review so the tour showcases a diff).
//   - MemoryID: an active memory in readableProjectIDs (preferring a memory
//     with multiple versions and provenance metadata).
func (q *Q) DemoTourResources(ctx context.Context, userID string, readableProjectIDs, reviewableProjectIDs []string) (DemoTourIDs, error) {
	var out DemoTourIDs

	if userID != "" {
		var sid string
		err := q.db.QueryRowContext(ctx, `SELECT s.id
			FROM sessions s
			JOIN agents a ON a.id = s.agent_id
			WHERE a.user_id = ?
			  AND EXISTS (SELECT 1 FROM injection_log il WHERE il.session_id = s.id)
			ORDER BY
			  (SELECT COUNT(*) FROM injection_log il WHERE il.session_id = s.id AND il.memory_ids <> '[]') DESC,
			  s.last_seen_at DESC,
			  s.id DESC
			LIMIT 1`, userID).Scan(&sid)
		if err != nil && err != sql.ErrNoRows {
			return out, mapErr(err, "session")
		}
		out.InjectionSessionID = sid
	}

	if len(reviewableProjectIDs) > 0 {
		var rid string
		err := q.db.QueryRowContext(ctx, `SELECT id
			FROM reviews
			WHERE project_id IN (`+placeholders(len(reviewableProjectIDs))+`)
			  AND status = 'pending'
			ORDER BY
			  CASE op WHEN 'update' THEN 0 WHEN 'add' THEN 1 ELSE 2 END,
			  created_at DESC,
			  id DESC
			LIMIT 1`, anySlice(reviewableProjectIDs)...).Scan(&rid)
		if err != nil && err != sql.ErrNoRows {
			return out, mapErr(err, "review")
		}
		out.ReviewID = rid
	}

	if len(readableProjectIDs) > 0 {
		var mid string
		err := q.db.QueryRowContext(ctx, `SELECT id
			FROM memories
			WHERE project_id IN (`+placeholders(len(readableProjectIDs))+`)
			  AND status = 'active'
			ORDER BY
			  (CASE WHEN version > 1 THEN 1 ELSE 0 END) DESC,
			  (CASE WHEN source_excerpt <> '' OR source_repo <> '' OR source_session_id IS NOT NULL THEN 1 ELSE 0 END) DESC,
			  version DESC,
			  updated_at DESC,
			  id DESC
			LIMIT 1`, anySlice(readableProjectIDs)...).Scan(&mid)
		if err != nil && err != sql.ErrNoRows {
			return out, mapErr(err, "memory")
		}
		out.MemoryID = mid
	}

	return out, nil
}
