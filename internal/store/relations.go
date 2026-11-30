package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// supersededSQL is the condition "memory <col> is superseded": a supersedes
// relation points at it from a memory that is active or archived. A pending
// (unapproved) or deleted replacement does not hide anything.
const supersededSQL = `EXISTS (SELECT 1 FROM memory_relations r JOIN memories f ON f.id = r.from_id
	WHERE r.to_id = %s AND r.type = 'supersedes' AND f.status IN ('active', 'archived'))`

// InsertRelation stores a relation. A duplicate (same from, to, type) is a
// conflict.
func (q *Q) InsertRelation(ctx context.Context, r *domain.Relation) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = domain.Now()
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO memory_relations
		(from_id, to_id, type, created_by_type, created_by_id, note, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.FromID, r.ToID, string(r.Type), string(r.CreatedBy.Type), r.CreatedBy.ID, r.Note, ts(r.CreatedAt))
	return mapErr(err, "relation")
}

// GetRelation returns one relation.
func (q *Q) GetRelation(ctx context.Context, from, to string, typ domain.RelationType) (*domain.Relation, error) {
	r, err := scanRelation(q.db.QueryRowContext(ctx, `SELECT `+relationCols+` FROM memory_relations
		WHERE from_id = ? AND to_id = ? AND type = ?`, from, to, string(typ)))
	return r, mapErr(err, "relation")
}

// DeleteRelation removes one relation.
func (q *Q) DeleteRelation(ctx context.Context, from, to string, typ domain.RelationType) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM memory_relations WHERE from_id = ? AND to_id = ? AND type = ?`,
		from, to, string(typ))
	return mustAffect(res, err, "relation")
}

const relationCols = `from_id, to_id, type, created_by_type, created_by_id, note, created_at`

func scanRelation(sc interface{ Scan(...any) error }) (*domain.Relation, error) {
	var (
		r                  domain.Relation
		typ, actorType, at string
	)
	if err := sc.Scan(&r.FromID, &r.ToID, &typ, &actorType, &r.CreatedBy.ID, &r.Note, &at); err != nil {
		return nil, err
	}
	r.Type, r.CreatedBy.Type, r.CreatedAt = domain.RelationType(typ), domain.ActorType(actorType), parseTS(at)
	return &r, nil
}

// ListRelations returns the relations from or to a memory, oldest first.
func (q *Q) ListRelations(ctx context.Context, memoryID string) ([]*domain.Relation, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+relationCols+` FROM memory_relations WHERE from_id = ?
		UNION ALL SELECT `+relationCols+` FROM memory_relations WHERE to_id = ?
		ORDER BY created_at, from_id, to_id`, memoryID, memoryID)
	if err != nil {
		return nil, mapErr(err, "relation")
	}
	defer rows.Close()
	var out []*domain.Relation
	for rows.Next() {
		r, err := scanRelation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRelationsFrom removes every relation of the given type from a
// memory (e.g. when a reviewer approves a memory without the relations it
// proposed).
func (q *Q) DeleteRelationsFrom(ctx context.Context, from string, typ domain.RelationType) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM memory_relations WHERE from_id = ? AND type = ?`, from, string(typ))
	return mapErr(err, "relation")
}

// attachDerived fills the fields of memories that are computed at read
// time: promotions, superseded_by and stale.
func (q *Q) attachDerived(ctx context.Context, ms []*domain.Memory) error {
	if len(ms) == 0 {
		return nil
	}
	if err := q.attachPromotions(ctx, ms); err != nil {
		return err
	}
	if err := q.attachSuperseded(ctx, ms); err != nil {
		return err
	}
	return q.attachStale(ctx, ms, domain.Now())
}

// attachSuperseded fills SupersededBy.
func (q *Q) attachSuperseded(ctx context.Context, ms []*domain.Memory) error {
	byID := make(map[string]*domain.Memory, len(ms))
	ids := make([]any, 0, len(ms))
	for _, m := range ms {
		if m != nil {
			m.SupersededBy = nil
			byID[m.ID] = m
			ids = append(ids, m.ID)
		}
	}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		rows, err := q.db.QueryContext(ctx, `SELECT r.to_id, r.from_id FROM memory_relations r JOIN memories f ON f.id = r.from_id
			WHERE r.type = 'supersedes' AND f.status IN ('active', 'archived') AND r.to_id IN (`+placeholders(len(chunk))+`)
			ORDER BY r.created_at, r.from_id`, chunk...)
		if err != nil {
			return mapErr(err, "relation")
		}
		for rows.Next() {
			var to, from string
			if err := rows.Scan(&to, &from); err != nil {
				rows.Close()
				return err
			}
			if m := byID[to]; m != nil {
				m.SupersededBy = append(m.SupersededBy, from)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	return nil
}

// attachStale fills Stale from each memory's project decay policy.
func (q *Q) attachStale(ctx context.Context, ms []*domain.Memory, now time.Time) error {
	need := map[string]bool{}
	for _, m := range ms {
		if m != nil && m.Status == domain.StatusActive && m.Mode == domain.ModeAuto {
			need[m.ProjectID] = true
		}
	}
	if len(need) == 0 {
		return nil
	}
	pols, err := q.ProjectPolicies(ctx, keys(need))
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m == nil {
			continue
		}
		if pol, ok := pols[m.ProjectID]; ok {
			m.Stale = pol.Stale(m, now)
		}
	}
	return nil
}

// ProjectPolicies returns the resolved policy of each project.
func (q *Q) ProjectPolicies(ctx context.Context, ids []string) (map[string]domain.Policy, error) {
	out := make(map[string]domain.Policy, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id, kind, settings FROM projects WHERE id IN (`+placeholders(len(ids))+`)`, anySlice(ids)...)
	if err != nil {
		return nil, mapErr(err, "project")
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind, settings string
		if err := rows.Scan(&id, &kind, &settings); err != nil {
			return nil, err
		}
		var s domain.ProjectSettings
		if err := json.Unmarshal([]byte(settings), &s); err != nil {
			return nil, err
		}
		out[id] = s.Policy(domain.ProjectKind(kind))
	}
	return out, rows.Err()
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
