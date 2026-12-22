package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

const reviewCols = `id, project_id, memory_id, op, proposed, base_version, proposer_type,
	proposer_id, session_id, reason, status, decided_by, decided_at, decision_note, created_at, supersede`

func scanReview(sc interface{ Scan(...any) error }) (*domain.Review, error) {
	var (
		r                                       domain.Review
		memoryID, sessionID, decidedBy, decided sql.NullString
		base, supersede                         sql.NullInt64
		proposed, proposerType, status, created string
	)
	if err := sc.Scan(&r.ID, &r.ProjectID, &memoryID, &r.Op, &proposed, &base, &proposerType,
		&r.Proposer.ID, &sessionID, &r.Reason, &status, &decidedBy, &decided, &r.DecisionNote, &created, &supersede); err != nil {
		return nil, err
	}
	r.MemoryID, r.SessionID, r.DecidedBy = memoryID.String, sessionID.String, decidedBy.String
	r.BaseVersion = int(base.Int64)
	r.Proposed = json.RawMessage(proposed)
	r.Proposer.Type, r.Status = domain.ActorType(proposerType), domain.ReviewStatus(status)
	r.DecidedAt, r.CreatedAt = parseNullTS(decided), parseTS(created)
	if supersede.Valid {
		b := supersede.Int64 != 0
		r.Supersede = &b
	}
	return &r, nil
}

// ReviewFilter selects reviews. ProjectIDs is required: callers pass the
// projects the principal may review; an empty list returns nothing.
type ReviewFilter struct {
	ProjectIDs []string
	MemoryID   string
	SessionID  string                // harness session (sessions.id) of the proposal
	Statuses   []domain.ReviewStatus // empty: any
	// Keyset cursor: only reviews strictly older than (BeforeCreated, BeforeID).
	BeforeCreated time.Time
	BeforeID      string
	Limit         int // default 50, max 500
}

// ListReviews returns reviews matching f, newest first.
func (q *Q) ListReviews(ctx context.Context, f ReviewFilter) ([]*domain.Review, error) {
	if len(f.ProjectIDs) == 0 {
		return nil, nil
	}
	where := []string{"project_id IN (" + placeholders(len(f.ProjectIDs)) + ")"}
	args := anySlice(f.ProjectIDs)
	if f.MemoryID != "" {
		where = append(where, "memory_id = ?")
		args = append(args, f.MemoryID)
	}
	if f.SessionID != "" {
		where = append(where, "session_id = ?")
		args = append(args, f.SessionID)
	}
	if len(f.Statuses) > 0 {
		where = append(where, "status IN ("+placeholders(len(f.Statuses))+")")
		for _, s := range f.Statuses {
			args = append(args, string(s))
		}
	}
	if f.BeforeID != "" {
		c := ts(f.BeforeCreated)
		where = append(where, "(created_at < ? OR (created_at = ? AND id < ?))")
		args = append(args, c, c, f.BeforeID)
	}
	args = append(args, clampLimit(f.Limit))
	rows, err := q.db.QueryContext(ctx, `SELECT `+reviewCols+` FROM reviews WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, mapErr(err, "review")
	}
	defer rows.Close()
	var out []*domain.Review
	for rows.Next() {
		r, err := scanReview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DecideReview records a decision on a pending review. supersede is the
// supersede decision of an approved add review that proposed supersedes
// relations (nil otherwise). It fails with ErrConflict if the review is no
// longer pending.
func (q *Q) DecideReview(ctx context.Context, id string, status domain.ReviewStatus, decidedBy, note string, supersede *bool, at time.Time) error {
	var sup any
	if supersede != nil {
		sup = 0
		if *supersede {
			sup = 1
		}
	}
	res, err := q.db.ExecContext(ctx, `UPDATE reviews SET status = ?, decided_by = ?, decided_at = ?, decision_note = ?, supersede = ?
		WHERE id = ? AND status = 'pending'`, string(status), nullStr(decidedBy), ts(at), note, sup, id)
	if err != nil {
		return mapErr(err, "review")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.Conflictf("review %s is no longer pending", id)
	}
	return nil
}

// HasPendingAddReview reports whether the creation of a memory is waiting
// for a decision.
func (q *Q) HasPendingAddReview(ctx context.Context, memoryID string) (bool, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM reviews
		WHERE memory_id = ? AND op = 'add' AND status = 'pending'`, memoryID).Scan(&n)
	return n > 0, mapErr(err, "review")
}

// SupersedeReviews marks the other pending reviews of a memory superseded.
func (q *Q) SupersedeReviews(ctx context.Context, memoryID, exceptID string, at time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE reviews SET status = 'superseded', decided_at = ?
		WHERE memory_id = ? AND id <> ? AND status = 'pending'`, ts(at), memoryID, exceptID)
	return mapErr(err, "review")
}

func clampLimit(n int) int {
	if n <= 0 {
		return 50
	}
	if n > 500 {
		return 500
	}
	return n
}
