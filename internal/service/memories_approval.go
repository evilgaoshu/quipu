package service

// A memory whose creation is still awaiting review, or was rejected, becomes
// usable only through a person's decision. Agents may archive, delete and
// restore such a memory, but none of that may activate it.

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// keepUnapproved adjusts an agent's change of an existing memory from prev to
// m so that it cannot stand in for a missing approval. A change that would
// activate a memory still under review leaves it pending instead. Without a
// pending review to decide it (it was rejected, for instance), activating it
// or bringing it back from deletion is refused.
func (s *MemoryService) keepUnapproved(ctx context.Context, q *store.Q, prev, m *domain.Memory) error {
	activates := m.Status == domain.StatusActive && prev.Status != domain.StatusActive
	undeletes := prev.Status == domain.StatusDeleted && m.Status != domain.StatusDeleted
	if !activates && !undeletes {
		return nil
	}
	history, err := q.ListVersions(ctx, m.ID)
	if err != nil {
		return err
	}
	if !awaitsPerson(history) {
		return nil
	}
	waiting, err := q.HasPendingAddReview(ctx, m.ID)
	if err != nil {
		return err
	}
	if !waiting {
		return domain.Forbiddenf("this memory was never approved; only a person can bring it back")
	}
	if activates {
		m.Status = domain.StatusPending
	}
	return nil
}

// awaitsPerson reports whether a history (oldest first) shows a memory that
// was pending or rejected and that no person has made active since.
func awaitsPerson(history []*domain.MemoryVersion) bool {
	waiting := false
	for _, v := range history {
		switch {
		case v.Snapshot.Status == domain.StatusActive && (v.Actor.Type == domain.ActorUser || v.Op == domain.OpApprove):
			waiting = false
		case v.Snapshot.Status == domain.StatusPending || v.Op == domain.OpReject:
			waiting = true
		}
	}
	return waiting
}
