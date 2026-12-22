package inject

// The inject_trust exemption for the session owner's "own writes" (design
// §8.2). Who created a memory is not enough: in a team project others may be
// able to change it afterwards. The exemption holds only if the memory was
// written by the owner's side (the user or one of their agents) and nobody
// else has ever changed what decides what is injected, and where: content,
// kind, mode, scope (repos and paths) or expiry. After such a change only a
// person's confirmation (trust=human) makes the memory injectable again;
// later edits or restores by the owner's agents do not. Changes that touch
// none of these (tags, archive, unarchive, delete, undelete) do not remove it.

import (
	"context"
	"slices"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// authoredByOwner reports whether m was originally written by the session
// owner or one of their own agents.
func (sc *sessionScope) authoredByOwner(m *domain.Memory) bool {
	return (m.Source.AgentID != "" && sc.ownAgents[m.Source.AgentID]) ||
		(m.CreatedBy.Type == domain.ActorUser && m.CreatedBy.ID == sc.userID)
}

// ownPersonal reports whether m lives in the session owner's personal
// project, which only the owner and their agents can write to.
func (sc *sessionScope) ownPersonal(m *domain.Memory) bool {
	pi := sc.projects[m.ProjectID]
	return pi != nil && pi.project.Kind == domain.ProjectPersonal && pi.project.OwnerUserID == sc.userID
}

// isOwnWrite reports whether m, as it is now, is the session owner's own
// write. Outside the owner's personal project it is true only after
// resolveOwnWrites has checked m's history.
func (sc *sessionScope) isOwnWrite(m *domain.Memory) bool {
	return sc.authoredByOwner(m) && (sc.ownPersonal(m) || sc.ownerHeld[m.ID])
}

func (sc *sessionScope) ownActor(a domain.Actor) bool {
	switch a.Type {
	case domain.ActorUser:
		return a.ID == sc.userID
	case domain.ActorAgent:
		return sc.ownAgents[a.ID]
	}
	return false
}

// resolveOwnWrites checks the history of those of mems whose own-write
// status matters: not human-confirmed, authored by the owner and open to
// changes by others. It runs one query for all of them, plus one more for
// those that someone else has ever touched. A memory without a record of
// every version from 1 to its current one is not treated as the owner's.
func (e *Engine) resolveOwnWrites(ctx context.Context, sc *sessionScope, mems []*domain.Memory) error {
	var refs []store.VersionRef
	for _, m := range mems {
		if m.Trust == domain.TrustHuman || !sc.authoredByOwner(m) || sc.ownPersonal(m) {
			continue
		}
		refs = append(refs, store.VersionRef{MemoryID: m.ID, Version: m.Version})
	}
	if len(refs) == 0 {
		return nil
	}
	authors, err := e.st.VersionAuthorship(ctx, refs, sc.userID)
	if err != nil {
		return err
	}
	var touched []store.VersionRef
	for _, r := range refs {
		a := authors[r.MemoryID] // zero if there is no history at all
		switch {
		case a.Latest != r.Version || a.Count != r.Version: // missing versions
		case a.ByOthers:
			touched = append(touched, r)
		default:
			sc.ownerHeld[r.MemoryID] = true
		}
	}
	if len(touched) == 0 {
		return nil
	}
	histories, err := e.st.ListVersionsUpTo(ctx, touched)
	if err != nil {
		return err
	}
	for _, r := range touched {
		if !changedByOthers(histories[r.MemoryID], sc.ownActor) {
			sc.ownerHeld[r.MemoryID] = true
		}
	}
	return nil
}

// changedByOthers reports whether any version in history (complete, oldest
// first) that was not made by the owner's side wrote the memory or changed
// what is injected.
func changedByOthers(history []*domain.MemoryVersion, own func(domain.Actor) bool) bool {
	for i, v := range history {
		if !own(v.Actor) && (i == 0 || changesInjection(&history[i-1].Snapshot, &v.Snapshot)) {
			return true
		}
	}
	return false
}

// changesInjection reports whether b differs from a in anything that decides
// what is injected, and where.
func changesInjection(a, b *domain.Memory) bool {
	return a.Content != b.Content || a.Kind != b.Kind || a.Mode != b.Mode ||
		!sameSet(a.Scope.Repos, b.Scope.Repos) || !sameSet(a.Scope.Paths, b.Scope.Paths) ||
		!sameExpiry(a.ExpiresAt, b.ExpiresAt)
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// sameExpiry compares at storage precision: a snapshot taken before the row
// was read back may carry a finer time.
func sameExpiry(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return store.FormatTime(*a) == store.FormatTime(*b)
}
