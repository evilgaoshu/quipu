package store

import (
	"context"
	"time"
)

// ContextSnapshot is a per-user deduplicated rule file snapshot (table
// context_snapshots) linked to a session via session_context.
type ContextSnapshot struct {
	UserID          string    `json:"user_id"`
	Hash            string    `json:"hash"`
	Kind            string    `json:"kind"`
	ContentRedacted string    `json:"content_redacted"`
	CreatedAt       time.Time `json:"created_at"`
}

// SessionContextRef links a session and repo-relative rule path to a
// user-scoped context snapshot hash (table session_context).
type SessionContextRef struct {
	SessionID    string    `json:"session_id"`
	Path         string    `json:"path"`
	SnapshotHash string    `json:"snapshot_hash"`
	SeenAt       time.Time `json:"seen_at"`
}

// ContextSnapshotInput is one rule file snapshot or hash reference to record.
// When ContentRedacted is empty, only an existing snapshot owned by userID is
// referenced (cross-user hashes are silently ignored).
type ContextSnapshotInput struct {
	Path            string
	Kind            string
	Hash            string
	ContentRedacted string
	SeenAt          time.Time
}

// SaveSessionContext stores rule file snapshots scoped to userID and records
// their per-session references atomically. Deduplication never crosses users.
func (q *Q) SaveSessionContext(ctx context.Context, userID, sessionID string, items []ContextSnapshotInput) error {
	for _, it := range items {
		at := it.SeenAt
		if at.IsZero() {
			at = time.Now().UTC()
		}
		if it.ContentRedacted != "" {
			if _, err := q.db.ExecContext(ctx, `INSERT INTO context_snapshots
					(user_id, hash, kind, content_redacted, created_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (user_id, hash) DO NOTHING`,
				userID, it.Hash, it.Kind, it.ContentRedacted, ts(at)); err != nil {
				return mapErr(err, "context snapshot")
			}
			if _, err := q.db.ExecContext(ctx, `INSERT INTO session_context
					(session_id, path, snapshot_hash, seen_at)
				VALUES (?, ?, ?, ?)
				ON CONFLICT (session_id, path) DO UPDATE SET
					snapshot_hash = excluded.snapshot_hash,
					seen_at       = excluded.seen_at`,
				sessionID, it.Path, it.Hash, ts(at)); err != nil {
				return mapErr(err, "session context")
			}
			continue
		}
		// Hash-only reference: link only if the snapshot already exists for
		// THIS user so callers cannot probe or reference another user's hash.
		if _, err := q.db.ExecContext(ctx, `INSERT INTO session_context
				(session_id, path, snapshot_hash, seen_at)
			SELECT ?, ?, cs.hash, ?
			FROM context_snapshots cs
			WHERE cs.user_id = ? AND cs.hash = ?
			ON CONFLICT (session_id, path) DO UPDATE SET
				snapshot_hash = excluded.snapshot_hash,
				seen_at       = excluded.seen_at`,
			sessionID, it.Path, ts(at), userID, it.Hash); err != nil {
			return mapErr(err, "session context")
		}
	}
	return nil
}

// ListSessionContext returns the context references recorded for a session.
func (q *Q) ListSessionContext(ctx context.Context, sessionID string) ([]SessionContextRef, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT session_id, path, snapshot_hash, seen_at
		FROM session_context WHERE session_id = ? ORDER BY path`, sessionID)
	if err != nil {
		return nil, mapErr(err, "session context")
	}
	defer rows.Close()
	var out []SessionContextRef
	for rows.Next() {
		var r SessionContextRef
		var seen string
		if err := rows.Scan(&r.SessionID, &r.Path, &r.SnapshotHash, &seen); err != nil {
			return nil, err
		}
		r.SeenAt = parseTS(seen)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListUserContextSnapshots returns all snapshots owned by userID (primarily for
// verification and maintenance).
func (q *Q) ListUserContextSnapshots(ctx context.Context, userID string) ([]ContextSnapshot, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT user_id, hash, kind, content_redacted, created_at
		FROM context_snapshots WHERE user_id = ? ORDER BY hash`, userID)
	if err != nil {
		return nil, mapErr(err, "context snapshot")
	}
	defer rows.Close()
	var out []ContextSnapshot
	for rows.Next() {
		var s ContextSnapshot
		var created string
		if err := rows.Scan(&s.UserID, &s.Hash, &s.Kind, &s.ContentRedacted, &created); err != nil {
			return nil, err
		}
		s.CreatedAt = parseTS(created)
		out = append(out, s)
	}
	return out, rows.Err()
}

// DeleteSessionContext removes session references to snapshots past retention,
// so that DeleteOrphanContextSnapshots can drop the content. all removes every
// reference (retain = "none"); otherwise those recorded before cutoff go, and a
// zero cutoff removes nothing.
func (q *Q) DeleteSessionContext(ctx context.Context, all bool, cutoff time.Time) (int64, error) {
	query, args := `DELETE FROM session_context`, []any{}
	if !all {
		if cutoff.IsZero() {
			return 0, nil
		}
		query += ` WHERE seen_at < ?`
		args = append(args, ts(cutoff))
	}
	res, err := q.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, mapErr(err, "session context")
	}
	return res.RowsAffected()
}

// DeleteOrphanContextSnapshots removes context_snapshots rows no longer
// referenced by any session belonging to the SAME user.
func (q *Q) DeleteOrphanContextSnapshots(ctx context.Context) (int64, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM context_snapshots
		WHERE NOT EXISTS (
			SELECT 1
			FROM session_context sc
			JOIN sessions s ON s.id = sc.session_id
			JOIN agents a ON a.id = s.agent_id
			WHERE a.user_id = context_snapshots.user_id
			  AND sc.snapshot_hash = context_snapshots.hash
		)`)
	if err != nil {
		return 0, mapErr(err, "context snapshot")
	}
	return res.RowsAffected()
}
