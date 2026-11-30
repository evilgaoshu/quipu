package service

import (
	"context"
	"fmt"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Memory decay (issue #24, design §4.5). A mode=auto memory that has not
// been used (injected or returned by search) or changed for the project's
// decay_days is stale: domain.Policy.Stale, a derived flag shown in lists
// and statistics. With decay = demote, Demote switches stale memories that
// are not human-confirmed to mode=manual, as the system actor, with a
// version ("update", reason "decay: ...") and an audit entry
// (memory.decay). Restoring the previous version, or setting mode=auto,
// undoes it; the change resets updated_at, so the memory is not stale again
// until another decay_days pass.

// DecayBatch bounds the memories demoted per project per run.
const DecayBatch = 500

// DecayResult reports one Demote run.
type DecayResult struct {
	Projects int            `json:"projects"`
	Demoted  int            `json:"demoted"`
	ByProj   map[string]int `json:"by_project"`
}

// Demote runs the decay job once at time now.
func (s *MemoryService) Demote(ctx context.Context, now time.Time) (*DecayResult, error) {
	projects, err := s.st.ListProjects(ctx, store.ProjectFilter{})
	if err != nil {
		return nil, err
	}
	out := &DecayResult{ByProj: map[string]int{}}
	sys := domain.SystemPrincipal()
	for _, proj := range projects {
		if proj.Archived() {
			continue
		}
		pol := proj.Settings.Policy(proj.Kind)
		cutoff, ok := pol.StaleCutoff(now)
		if !ok || pol.Decay != domain.DecayDemote {
			continue
		}
		out.Projects++
		ids, err := s.st.ListStaleIDs(ctx, proj.ID, cutoff, true, DecayBatch)
		if err != nil {
			return out, err
		}
		reason := fmt.Sprintf("decay: not used for %d days (project decay=demote)", pol.DecayDays)
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			manual := domain.ModeManual
			_, err := s.mutate(ctx, sys, id, mutation{
				op: domain.OpUpdate, reviewOp: "update", perm: domain.PermUpdate, reason: reason,
				action:   "memory.decay",
				proposed: map[string]any{"mode": manual},
				apply: func(m *domain.Memory) error {
					// Re-check inside the transaction: the memory may have
					// been used or changed since it was listed.
					if !pol.Demotable(m, now) {
						return errSkip
					}
					m.Mode = manual
					return nil
				},
			})
			if err == errSkip {
				continue
			}
			if err != nil {
				s.log.Warn("decay: demote", "memory", id, "err", err)
				continue
			}
			out.Demoted++
			out.ByProj[proj.ID]++
		}
	}
	return out, nil
}

var errSkip = fmt.Errorf("skip")
