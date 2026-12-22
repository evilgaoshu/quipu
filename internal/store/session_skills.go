package store

import (
	"context"
	"database/sql"
	"time"
)

// SessionSkill aggregates invocations of one skill by one trigger within a
// session (table session_skills).
type SessionSkill struct {
	SessionID    string    `json:"session_id"`
	Name         string    `json:"name"`
	Trigger      string    `json:"trigger"` // user | agent
	ArgsRedacted string    `json:"args_redacted,omitempty"`
	SnapshotHash string    `json:"snapshot_hash,omitempty"`
	Uses         int       `json:"uses"`
	FirstAt      time.Time `json:"first_at"`
	LastAt       time.Time `json:"last_at"`
}

// UpsertSessionSkills merges skill invocations into session_skills. Rows with
// the same (session_id, name, trigger) accumulate uses, replace args_redacted
// with the latest invocation's args, preserve an existing non-NULL
// snapshot_hash when the new one is empty, and widen [first_at, last_at].
func (q *Q) UpsertSessionSkills(ctx context.Context, sessionID string, skills []SessionSkill) error {
	for _, sk := range skills {
		uses := sk.Uses
		if uses <= 0 {
			uses = 1
		}
		first := ts(sk.FirstAt)
		last := ts(sk.LastAt)
		if sk.FirstAt.IsZero() && sk.LastAt.IsZero() {
			now := ts(time.Now().UTC())
			first, last = now, now
		} else if sk.FirstAt.IsZero() {
			first = last
		} else if sk.LastAt.IsZero() {
			last = first
		}
		if _, err := q.db.ExecContext(ctx, `INSERT INTO session_skills
				(session_id, name, trigger, args_redacted, snapshot_hash, uses, first_at, last_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (session_id, name, trigger) DO UPDATE SET
				uses          = session_skills.uses + excluded.uses,
				args_redacted = excluded.args_redacted,
				snapshot_hash = COALESCE(excluded.snapshot_hash, session_skills.snapshot_hash),
				first_at      = MIN(session_skills.first_at, excluded.first_at),
				last_at       = MAX(session_skills.last_at, excluded.last_at)`,
			sessionID, sk.Name, sk.Trigger, sk.ArgsRedacted, nullStr(sk.SnapshotHash), uses, first, last); err != nil {
			return mapErr(err, "session skill")
		}
	}
	return nil
}

// ListSessionSkills returns the recorded skills of a session ordered by name
// and trigger.
func (q *Q) ListSessionSkills(ctx context.Context, sessionID string) ([]SessionSkill, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT session_id, name, trigger, args_redacted, snapshot_hash, uses, first_at, last_at
		FROM session_skills WHERE session_id = ? ORDER BY name, trigger`, sessionID)
	if err != nil {
		return nil, mapErr(err, "session skill")
	}
	defer rows.Close()
	var out []SessionSkill
	for rows.Next() {
		var sk SessionSkill
		var hash sql.NullString
		var first, last string
		if err := rows.Scan(&sk.SessionID, &sk.Name, &sk.Trigger, &sk.ArgsRedacted, &hash, &sk.Uses, &first, &last); err != nil {
			return nil, err
		}
		if hash.Valid {
			sk.SnapshotHash = hash.String
		}
		sk.FirstAt, sk.LastAt = parseTS(first), parseTS(last)
		out = append(out, sk)
	}
	return out, rows.Err()
}

// ClearSessionSkillArgs wipes stored skill arguments past retention, keeping
// name, uses and snapshot hash. all clears every row (retain = "none");
// otherwise rows last used before cutoff are cleared, and a zero cutoff clears
// nothing.
func (q *Q) ClearSessionSkillArgs(ctx context.Context, all bool, cutoff time.Time) (int64, error) {
	query, args := `UPDATE session_skills SET args_redacted = '' WHERE args_redacted <> ''`, []any{}
	if !all {
		if cutoff.IsZero() {
			return 0, nil
		}
		query += ` AND last_at < ?`
		args = append(args, ts(cutoff))
	}
	res, err := q.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, mapErr(err, "session skill")
	}
	return res.RowsAffected()
}
