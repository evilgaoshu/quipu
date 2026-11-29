package store

import (
	"context"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Promotion links a promoted copy to its source memory.
type Promotion struct {
	TargetMemoryID  string
	TargetProjectID string
	SourceMemoryID  string
	SourceProjectID string
	Actor           domain.Actor
	CreatedAt       time.Time
}

// InsertPromotion records a promotion.
func (q *Q) InsertPromotion(ctx context.Context, p *Promotion) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO memory_promotions
		(target_memory_id, target_project_id, source_memory_id, source_project_id, actor_type, actor_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.TargetMemoryID, p.TargetProjectID, p.SourceMemoryID, p.SourceProjectID,
		string(p.Actor.Type), p.Actor.ID, ts(p.CreatedAt))
	return mapErr(err, "memory promotion")
}

// attachPromotions fills PromotedFrom and PromotedTo.
func (q *Q) attachPromotions(ctx context.Context, ms []*domain.Memory) error {
	if len(ms) == 0 {
		return nil
	}
	byID := make(map[string]*domain.Memory, len(ms))
	ids := make([]any, 0, len(ms))
	for _, m := range ms {
		if m == nil {
			continue
		}
		byID[m.ID] = m
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	ph := placeholders(len(ids))
	args := append(append([]any{}, ids...), ids...)
	rows, err := q.db.QueryContext(ctx, `SELECT target_memory_id, target_project_id, source_memory_id, source_project_id,
		actor_type, actor_id, created_at FROM memory_promotions
		WHERE target_memory_id IN (`+ph+`) OR source_memory_id IN (`+ph+`) ORDER BY created_at, target_memory_id`, args...)
	if err != nil {
		return mapErr(err, "memory promotion")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			p             Promotion
			actorType, at string
		)
		if err := rows.Scan(&p.TargetMemoryID, &p.TargetProjectID, &p.SourceMemoryID, &p.SourceProjectID,
			&actorType, &p.Actor.ID, &at); err != nil {
			return err
		}
		p.Actor.Type, p.CreatedAt = domain.ActorType(actorType), parseTS(at)
		if m := byID[p.TargetMemoryID]; m != nil {
			m.PromotedFrom = &domain.PromotionRef{MemoryID: p.SourceMemoryID, ProjectID: p.SourceProjectID, At: p.CreatedAt, Actor: p.Actor}
		}
		if m := byID[p.SourceMemoryID]; m != nil {
			m.PromotedTo = append(m.PromotedTo, domain.PromotionRef{MemoryID: p.TargetMemoryID, ProjectID: p.TargetProjectID, At: p.CreatedAt, Actor: p.Actor})
		}
	}
	return rows.Err()
}

// ---- review counts ----

// CountPendingReviews returns project_id -> number of pending reviews for
// the given projects.
func (q *Q) CountPendingReviews(ctx context.Context, projectIDs []string) (map[string]int, error) {
	out := map[string]int{}
	if len(projectIDs) == 0 {
		return out, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT project_id, count(*) FROM reviews WHERE status = 'pending'
		AND project_id IN (`+placeholders(len(projectIDs))+`) GROUP BY project_id`, anySlice(projectIDs)...)
	if err != nil {
		return nil, mapErr(err, "review")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
