package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Extraction lease statuses (table extraction_leases).
const (
	LeaseStatusLeased    = "leased"
	LeaseStatusCompleted = "completed"
	LeaseStatusFailed    = "failed"
	LeaseStatusExpired   = "expired"
)

// ExtractionLease tracks a client-side extraction chunk lease.
type ExtractionLease struct {
	ID         string     `json:"id"`
	SessionID  string     `json:"session_id"`
	AgentID    string     `json:"agent_id"`
	LeaseToken string     `json:"-"` // SHA-256 hex digest of the bearer lease token
	FromSeq    int64      `json:"from_seq"`
	ToSeq      int64      `json:"to_seq"`
	ChunkAt    time.Time  `json:"chunk_at"`
	Status     string     `json:"status"`
	Attempts   int        `json:"attempts"`
	ClaimedAt  time.Time  `json:"claimed_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
}

const extractionLeaseCols = `id, session_id, agent_id, lease_token, from_seq, to_seq, chunk_at,
	status, attempts, claimed_at, expires_at, finished_at, last_error`

func scanExtractionLease(sc interface{ Scan(...any) error }) (*ExtractionLease, error) {
	var (
		l                           ExtractionLease
		chunkAt, claimedAt, expires string
		finished                    sql.NullString
	)
	if err := sc.Scan(&l.ID, &l.SessionID, &l.AgentID, &l.LeaseToken, &l.FromSeq, &l.ToSeq,
		&chunkAt, &l.Status, &l.Attempts, &claimedAt, &expires, &finished, &l.LastError); err != nil {
		return nil, err
	}
	l.ChunkAt = parseTS(chunkAt)
	l.ClaimedAt = parseTS(claimedAt)
	l.ExpiresAt = parseTS(expires)
	l.FinishedAt = parseNullTS(finished)
	return &l, nil
}

// InsertExtractionLease stores a new client extraction lease.
func (q *Q) InsertExtractionLease(ctx context.Context, l *ExtractionLease) error {
	if l.ID == "" {
		l.ID = domain.NewID()
	}
	if l.ClaimedAt.IsZero() {
		l.ClaimedAt = domain.Now()
	}
	if l.ChunkAt.IsZero() {
		l.ChunkAt = l.ClaimedAt
	}
	if l.Status == "" {
		l.Status = LeaseStatusLeased
	}
	if l.Attempts <= 0 {
		l.Attempts = 1
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO extraction_leases
		(id, session_id, agent_id, lease_token, from_seq, to_seq, chunk_at, status, attempts, claimed_at, expires_at, finished_at, last_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.SessionID, l.AgentID, l.LeaseToken, l.FromSeq, l.ToSeq, ts(l.ChunkAt),
		l.Status, l.Attempts, ts(l.ClaimedAt), ts(l.ExpiresAt), tsPtr(l.FinishedAt), l.LastError)
	return mapErr(err, "extraction lease")
}

// GetExtractionLease returns a lease by id.
func (q *Q) GetExtractionLease(ctx context.Context, id string) (*ExtractionLease, error) {
	l, err := scanExtractionLease(q.db.QueryRowContext(ctx, `SELECT `+extractionLeaseCols+` FROM extraction_leases WHERE id = ?`, id))
	return l, mapErr(err, "extraction lease")
}

// ExpireExtractionLeases marks leased rows past expires_at as expired.
func (q *Q) ExpireExtractionLeases(ctx context.Context, now time.Time) (int64, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE extraction_leases
		SET status = ?, finished_at = ?, last_error = CASE WHEN last_error = '' THEN 'lease expired' ELSE last_error END
		WHERE status = ? AND expires_at <= ?`,
		LeaseStatusExpired, ts(now), LeaseStatusLeased, ts(now))
	if err != nil {
		return 0, mapErr(err, "extraction lease")
	}
	return res.RowsAffected()
}

// HasActiveExtractionLease reports whether sessionID has an unexpired active lease.
func (q *Q) HasActiveExtractionLease(ctx context.Context, sessionID string, now time.Time) (bool, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM extraction_leases
		WHERE session_id = ? AND status = ? AND expires_at > ?`,
		sessionID, LeaseStatusLeased, ts(now)).Scan(&n)
	return n > 0, mapErr(err, "extraction lease")
}

// CountFailedExtractionLeases returns how many failed or expired leases exist
// for the exact chunk range (sessionID, fromSeq, toSeq).
func (q *Q) CountFailedExtractionLeases(ctx context.Context, sessionID string, fromSeq, toSeq int64) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM extraction_leases
		WHERE session_id = ? AND from_seq = ? AND to_seq = ? AND status IN (?, ?)`,
		sessionID, fromSeq, toSeq, LeaseStatusFailed, LeaseStatusExpired).Scan(&n)
	return n, mapErr(err, "extraction lease")
}

// CountFailedExtractionLeasesFrom returns how many failed or expired leases exist
// starting at fromSeq for sessionID.
func (q *Q) CountFailedExtractionLeasesFrom(ctx context.Context, sessionID string, fromSeq int64) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM extraction_leases
		WHERE session_id = ? AND from_seq = ? AND status IN (?, ?)`,
		sessionID, fromSeq, LeaseStatusFailed, LeaseStatusExpired).Scan(&n)
	return n, mapErr(err, "extraction lease")
}

// FinishExtractionLease transitions an active leased row to a terminal status.
// It returns true if the row was updated (was still in status='leased').
func (q *Q) FinishExtractionLease(ctx context.Context, id, status, lastErr string, at time.Time) (bool, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE extraction_leases
		SET status = ?, finished_at = ?, last_error = ?
		WHERE id = ? AND status = ?`,
		status, ts(at), lastErr, id, LeaseStatusLeased)
	if err != nil {
		return false, mapErr(err, "extraction lease")
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// PendingClientSessions returns sessions owned by agentID that have unextracted
// user events and no active unexpired lease, most recently seen first.
func (q *Q) PendingClientSessions(ctx context.Context, agentID string, now time.Time, limit int) ([]*HarnessSession, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+harnessSessionCols+` FROM sessions s
		WHERE s.agent_id = ?
		  AND EXISTS (SELECT 1 FROM session_events e WHERE e.session_id = s.id AND e.seq > s.extracted_seq AND e.role = 'user')
		  AND NOT EXISTS (SELECT 1 FROM extraction_leases l WHERE l.session_id = s.id AND l.status = ? AND l.expires_at > ?)
		ORDER BY s.last_seen_at DESC, s.id DESC LIMIT ?`,
		agentID, LeaseStatusLeased, ts(now), clampLimit(limit))
	if err != nil {
		return nil, mapErr(err, "session")
	}
	defer rows.Close()
	var out []*HarnessSession
	for rows.Next() {
		s, err := scanHarnessSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
