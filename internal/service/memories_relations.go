package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Memory relations (issue #25, design §4.4): supersedes | related |
// contradicts, stored in memory_relations. A memory superseded by an active
// or archived memory is not injected and is ranked down in search.
//
// Permissions:
//   - read the memory to list its relations; relations whose other side the
//     caller cannot read are left out;
//   - add: update on the source memory's project, and on the target's
//     project for supersedes (it hides the target), read otherwise; an agent
//     cannot supersede a human-confirmed memory directly (memory_add with
//     supersedes queues a review instead);
//   - remove: users with update on either side; agents only relations they
//     created, with update on the source.

// RelationView is a relation as seen from one memory.
type RelationView struct {
	FromID string              `json:"from_id"`
	ToID   string              `json:"to_id"`
	Type   domain.RelationType `json:"type"`
	// Direction is outgoing (this memory is from_id) or incoming.
	Direction string `json:"direction"`
	// Other summarises the memory on the other side.
	Other RelatedMemory `json:"other"`
	// Effective: for supersedes, whether the relation currently hides the
	// target (the source is active or archived).
	Effective     bool         `json:"effective"`
	CreatedBy     domain.Actor `json:"created_by"`
	CreatedByName string       `json:"created_by_name,omitempty"`
	Note          string       `json:"note,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
}

// RelatedMemory is a short view of the other side of a relation.
type RelatedMemory struct {
	ID        string              `json:"id"`
	ProjectID string              `json:"project_id"`
	Kind      domain.MemoryKind   `json:"kind"`
	Mode      domain.MemoryMode   `json:"mode"`
	Status    domain.MemoryStatus `json:"status"`
	Trust     domain.Trust        `json:"trust"`
	// Content is truncated to 200 characters.
	Content string `json:"content"`
}

// Relation directions.
const (
	DirOutgoing = "outgoing"
	DirIncoming = "incoming"
)

// AddRelationInput is the body of POST /v1/memories/{id}/relations.
type AddRelationInput struct {
	ToID string              `json:"to_id"`
	Type domain.RelationType `json:"type"`
	Note string              `json:"note,omitempty"`
}

// RemoveRelationInput identifies a relation of a memory: give to_id for an
// outgoing relation or from_id for an incoming one.
type RemoveRelationInput struct {
	ToID   string              `json:"to_id,omitempty"`
	FromID string              `json:"from_id,omitempty"`
	Type   domain.RelationType `json:"type"`
}

func cleanID(id string) string { return strings.TrimPrefix(strings.TrimSpace(id), "m:") }

// Relations lists the relations of a memory. Requires read.
func (s *MemoryService) Relations(ctx context.Context, p *domain.Principal, id string) ([]*RelationView, error) {
	m, err := s.Get(ctx, p, cleanID(id))
	if err != nil {
		return nil, err
	}
	rels, err := s.st.ListRelations(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	out := []*RelationView{}
	readable := map[string]bool{}
	canRead := func(projectID string) bool {
		ok, seen := readable[projectID]
		if !seen {
			proj, err := s.st.GetProject(ctx, projectID)
			ok = err == nil && s.az.Require(ctx, p, proj, domain.PermRead) == nil
			readable[projectID] = ok
		}
		return ok
	}
	var actors []domain.Actor
	for _, r := range rels {
		v := &RelationView{FromID: r.FromID, ToID: r.ToID, Type: r.Type, Direction: DirOutgoing,
			CreatedBy: r.CreatedBy, Note: r.Note, CreatedAt: r.CreatedAt}
		otherID, from := r.ToID, m
		if r.ToID == m.ID {
			v.Direction, otherID = DirIncoming, r.FromID
		}
		other, err := s.st.GetMemory(ctx, otherID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			return nil, err
		}
		if !canRead(other.ProjectID) || (p.IsAgent() && other.Status == domain.StatusDeleted) {
			continue
		}
		if v.Direction == DirIncoming {
			from = other
		}
		v.Effective = r.Type == domain.RelSupersedes && (from.Status == domain.StatusActive || from.Status == domain.StatusArchived)
		v.Other = RelatedMemory{ID: other.ID, ProjectID: other.ProjectID, Kind: other.Kind, Mode: other.Mode,
			Status: other.Status, Trust: other.Trust, Content: domain.TruncateRunes(other.Content, 200)}
		out = append(out, v)
		actors = append(actors, r.CreatedBy)
	}
	if s.names != nil && len(actors) > 0 {
		names, err := s.names(ctx, actors)
		if err == nil {
			for _, v := range out {
				v.CreatedByName = names[v.CreatedBy]
			}
		}
	}
	return out, nil
}

// AddRelation records a relation from memory id to in.ToID.
func (s *MemoryService) AddRelation(ctx context.Context, p *domain.Principal, id string, in AddRelationInput) (*RelationView, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	if !in.Type.Valid() {
		return nil, domain.InvalidFieldf("type", "type %q: want supersedes|related|contradicts", in.Type)
	}
	fromID, toID := cleanID(id), cleanID(in.ToID)
	if toID == "" {
		return nil, domain.InvalidFieldf("to_id", "to_id is required")
	}
	if fromID == toID {
		return nil, domain.InvalidFieldf("to_id", "a memory cannot be related to itself")
	}
	note := domain.TruncateRunes(strings.TrimSpace(in.Note), domain.RelationNoteLimit)
	err := s.st.InTx(ctx, func(q *store.Q) error {
		from, err := s.relationSide(ctx, q, p, fromID, domain.PermUpdate)
		if err != nil {
			return err
		}
		need := domain.PermRead
		if in.Type == domain.RelSupersedes {
			need = domain.PermUpdate
		}
		to, err := s.relationSide(ctx, q, p, toID, need)
		if err != nil {
			return domain.WithField(err, "to_id")
		}
		if in.Type == domain.RelSupersedes {
			if p.IsAgent() && to.Trust == domain.TrustHuman {
				return domain.Forbiddenf("agents cannot supersede a human-confirmed memory directly; " +
					"write the replacement with memory_add and supersedes (it goes to review)")
			}
			if _, err := q.GetRelation(ctx, to.ID, from.ID, domain.RelSupersedes); err == nil {
				return domain.Conflictf("memory %s already supersedes %s", to.ID, from.ID)
			}
		}
		r := &domain.Relation{FromID: from.ID, ToID: to.ID, Type: in.Type, CreatedBy: p.Actor(), Note: note}
		if err := q.InsertRelation(ctx, r); err != nil {
			return err
		}
		return s.auditRelation(ctx, q, p, "memory.relate", from, to, in.Type, note)
	})
	if err != nil {
		return nil, err
	}
	return s.findRelationView(ctx, p, fromID, toID, in.Type)
}

func (s *MemoryService) findRelationView(ctx context.Context, p *domain.Principal, from, to string, typ domain.RelationType) (*RelationView, error) {
	views, err := s.Relations(ctx, p, from)
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if v.FromID == from && v.ToID == to && v.Type == typ {
			return v, nil
		}
	}
	return nil, domain.NotFoundf("relation not found")
}

// RemoveRelation deletes a relation of memory id.
func (s *MemoryService) RemoveRelation(ctx context.Context, p *domain.Principal, id string, in RemoveRelationInput) error {
	if err := requirePrincipal(p); err != nil {
		return err
	}
	if !in.Type.Valid() {
		return domain.InvalidFieldf("type", "type %q: want supersedes|related|contradicts", in.Type)
	}
	self := cleanID(id)
	fromID, toID := self, cleanID(in.ToID)
	if (in.ToID == "") == (in.FromID == "") {
		return domain.Invalidf("give exactly one of to_id (outgoing relation) or from_id (incoming relation)")
	}
	if in.FromID != "" {
		fromID, toID = cleanID(in.FromID), self
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		// The memory in the path must be readable.
		if _, err := s.relationSide(ctx, q, p, self, domain.PermRead); err != nil {
			return err
		}
		r, err := q.GetRelation(ctx, fromID, toID, in.Type)
		if err != nil {
			return err
		}
		from, errFrom := q.GetMemory(ctx, fromID)
		to, errTo := q.GetMemory(ctx, toID)
		if errFrom != nil || errTo != nil {
			return domain.NotFoundf("relation not found")
		}
		allowed := false
		if p.IsAgent() {
			allowed = r.CreatedBy == p.Actor() && s.requireOnMemoryQ(ctx, q, p, from, domain.PermUpdate) == nil
		} else {
			allowed = s.requireOnMemoryQ(ctx, q, p, from, domain.PermUpdate) == nil ||
				s.requireOnMemoryQ(ctx, q, p, to, domain.PermUpdate) == nil
		}
		if !allowed {
			if s.requireOnMemoryQ(ctx, q, p, from, domain.PermRead) != nil && s.requireOnMemoryQ(ctx, q, p, to, domain.PermRead) != nil {
				return domain.NotFoundf("relation not found")
			}
			return domain.Forbiddenf("not allowed to remove this relation")
		}
		if err := q.DeleteRelation(ctx, fromID, toID, in.Type); err != nil {
			return err
		}
		return s.auditRelation(ctx, q, p, "memory.unrelate", from, to, in.Type, "")
	})
}

// relationSide loads a memory for a relation and checks perm on it.
func (s *MemoryService) relationSide(ctx context.Context, q *store.Q, p *domain.Principal, id string, perm domain.Perm) (*domain.Memory, error) {
	m, err := q.GetMemory(ctx, id)
	if err != nil {
		return nil, err
	}
	if m.Status == domain.StatusDeleted {
		if p.IsAgent() {
			return nil, domain.NotFoundf("memory not found")
		}
		if perm != domain.PermRead {
			return nil, domain.Invalidf("memory %s is deleted", m.ID)
		}
	}
	if err := s.requireOnMemoryQ(ctx, q, p, m, perm); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *MemoryService) auditRelation(ctx context.Context, q *store.Q, p *domain.Principal, action string,
	from, to *domain.Memory, typ domain.RelationType, note string) error {
	meta := map[string]any{"from_id": from.ID, "to_id": to.ID, "type": typ}
	if note != "" {
		meta["note"] = auditReason(note)
	}
	if err := s.audit(ctx, q, p, action, "memory", from.ID, from.ProjectID, meta); err != nil {
		return err
	}
	if to.ProjectID != from.ProjectID {
		return s.audit(ctx, q, p, action, "memory", to.ID, to.ProjectID, meta)
	}
	return nil
}

// writeRelations are the relations requested with a new memory.
type writeRelations struct {
	supersedes []string
	related    []string
}

func (w writeRelations) proposal() map[string]any {
	if len(w.supersedes) == 0 && len(w.related) == 0 {
		return nil
	}
	out := map[string]any{}
	if len(w.supersedes) > 0 {
		out["supersedes"] = w.supersedes
	}
	if len(w.related) > 0 {
		out["related"] = w.related
	}
	return out
}

// checkWriteRelations validates the relations of a new memory. touchesHuman
// reports a superseded memory with trust=human.
func (s *MemoryService) checkWriteRelations(ctx context.Context, p *domain.Principal, supersedes, related []string) (writeRelations, bool, error) {
	var (
		w     writeRelations
		human bool
		seen  = map[string]bool{}
	)
	if len(supersedes)+len(related) > MaxRelationsPerWrite {
		return w, false, domain.InvalidFieldf("supersedes", "at most %d related memories per write", MaxRelationsPerWrite)
	}
	for _, list := range []struct {
		ids  []string
		perm domain.Perm
		dst  *[]string
	}{{supersedes, domain.PermUpdate, &w.supersedes}, {related, domain.PermRead, &w.related}} {
		for _, raw := range list.ids {
			id := cleanID(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			m, err := s.relationSide(ctx, s.st.Q, p, id, list.perm)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					return w, false, domain.InvalidFieldf("supersedes", "memory %s not found", id)
				}
				return w, false, domain.WithField(err, "supersedes")
			}
			if list.perm == domain.PermUpdate && m.Trust == domain.TrustHuman {
				human = true
			}
			*list.dst = append(*list.dst, m.ID)
		}
	}
	return w, human, nil
}

// insertWriteRelations records the relations of a memory that is (now)
// active. Targets that disappeared meanwhile are skipped; a supersedes
// whose target the actor may no longer update is recorded as related.
func (s *MemoryService) insertWriteRelations(ctx context.Context, q *store.Q, p *domain.Principal, m *domain.Memory, w writeRelations, note string) error {
	add := func(to string, typ domain.RelationType) error {
		target, err := q.GetMemory(ctx, to)
		if err != nil || target.Status == domain.StatusDeleted || target.ID == m.ID {
			return nil
		}
		if s.requireOnMemoryQ(ctx, q, p, target, domain.PermRead) != nil {
			return nil
		}
		if typ == domain.RelSupersedes && s.requireOnMemoryQ(ctx, q, p, target, domain.PermUpdate) != nil {
			typ = domain.RelRelated
		}
		if _, err := q.GetRelation(ctx, m.ID, to, typ); err == nil {
			return nil
		}
		if err := q.InsertRelation(ctx, &domain.Relation{FromID: m.ID, ToID: to, Type: typ, CreatedBy: p.Actor(), Note: note}); err != nil {
			return err
		}
		return s.auditRelation(ctx, q, p, "memory.relate", m, target, typ, note)
	}
	for _, id := range w.supersedes {
		if err := add(id, domain.RelSupersedes); err != nil {
			return err
		}
	}
	for _, id := range w.related {
		if err := add(id, domain.RelRelated); err != nil {
			return err
		}
	}
	return nil
}
