package service

import (
	"context"
	"errors"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Unarchive makes an archived memory active again (a new "restore"
// version). Requires update; an agent unarchiving a human-confirmed memory
// produces a review item.
func (s *MemoryService) Unarchive(ctx context.Context, p *domain.Principal, id, reason string) (*MutationResult, error) {
	return s.mutate(ctx, p, id, mutation{
		op: domain.OpRestore, reviewOp: "unarchive", perm: domain.PermUpdate, reason: reason, action: "memory.unarchive",
		proposed: map[string]any{"status": domain.StatusActive},
		apply: func(m *domain.Memory) error {
			if m.Status != domain.StatusArchived {
				return domain.Conflictf("memory is not archived (status %s)", m.Status)
			}
			m.Status = domain.StatusActive
			return nil
		},
	})
}

// PromoteInput describes a promotion.
type PromoteInput struct {
	// ProjectID is the team project to copy the memory into.
	ProjectID string `json:"project_id"`
	// ArchiveSource also archives the original memory.
	ArchiveSource bool   `json:"archive_source,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// PromoteResult is the outcome of a promotion.
type PromoteResult struct {
	// Memory is the new memory in the team project.
	Memory *domain.Memory `json:"memory"`
	// Source is the original memory (archived if requested), with
	// promoted_to listing its copies.
	Source *domain.Memory `json:"source"`
}

// Promote copies a memory into a team project (design §3.4, decision for
// open question 2): the copy is a new memory with trust=human, its own
// history starting at version 1, and promoted_from pointing at the
// original, which stays where it is (optionally archived) and lists the
// copy in promoted_to.
//
// Only users can promote, and they need read on the source project (update
// as well to archive it) and write on the team project. Agents cannot
// promote; they can only propose a memory to the team project with
// memory_add, which goes through the project's review policy.
func (s *MemoryService) Promote(ctx context.Context, p *domain.Principal, id string, in PromoteInput) (*PromoteResult, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ProjectID) == "" {
		return nil, domain.InvalidFieldf("project_id", "project_id is required")
	}
	var newID, srcID string
	err := s.st.InTx(ctx, func(q *store.Q) error {
		src, err := q.GetMemory(ctx, id)
		if err != nil {
			return err
		}
		need := domain.PermRead
		if in.ArchiveSource {
			need |= domain.PermUpdate
		}
		if err := s.requireOnMemoryQ(ctx, q, p, src, need); err != nil {
			return err
		}
		if src.Status != domain.StatusActive {
			return domain.Conflictf("only active memories can be promoted (status %s)", src.Status)
		}
		srcProj, err := q.GetProject(ctx, src.ProjectID)
		if err != nil {
			return err
		}
		target, err := q.GetProject(ctx, in.ProjectID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.WithField(err, "project_id")
			}
			return err
		}
		if err := s.az.Require(ctx, p, target, domain.PermWrite); err != nil {
			return domain.WithField(err, "project_id")
		}
		if target.Kind != domain.ProjectTeam {
			return domain.InvalidFieldf("project_id", "memories can only be promoted into a team project")
		}
		if target.ID == src.ProjectID {
			return domain.InvalidFieldf("project_id", "the memory is already in this project")
		}
		dups, err := q.FindMemoryByHash(ctx, target.ID, src.ContentHash)
		if err != nil {
			return err
		}
		for _, d := range dups {
			if d.Status == domain.StatusActive || d.Status == domain.StatusPending {
				return domain.Conflictf("the team project already has this memory (%s)", d.ID)
			}
		}
		now := domain.Now()
		m := &domain.Memory{
			ID:          domain.NewID(),
			ProjectID:   target.ID,
			Content:     src.Content,
			ContentHash: src.ContentHash,
			Kind:        src.Kind,
			Mode:        src.Mode,
			Status:      domain.StatusActive,
			Trust:       domain.TrustHuman,
			Scope:       src.Scope,
			Source:      src.Source,
			CreatedBy:   p.Actor(),
			Version:     1,
			ExpiresAt:   src.ExpiresAt,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := q.InsertMemory(ctx, m); err != nil {
			return err
		}
		reason := "promoted from " + src.ID + " (project " + srcProj.Name + ")"
		if r := strings.TrimSpace(in.Reason); r != "" {
			reason += ": " + r
		}
		if err := s.insertVersion(ctx, q, m, domain.OpCreate, p, reason); err != nil {
			return err
		}
		if err := q.InsertPromotion(ctx, &store.Promotion{TargetMemoryID: m.ID, TargetProjectID: target.ID,
			SourceMemoryID: src.ID, SourceProjectID: src.ProjectID, Actor: p.Actor(), CreatedAt: now}); err != nil {
			return err
		}
		if err := s.runHooks(ctx, q, MemoryEvent{Op: domain.OpCreate, Memory: m, Actor: p.Actor()}); err != nil {
			return err
		}
		meta := map[string]any{"source_memory_id": src.ID, "source_project_id": src.ProjectID,
			"target_memory_id": m.ID, "target_project_id": target.ID, "content_hash": m.ContentHash,
			"archive_source": in.ArchiveSource}
		if r := auditReason(in.Reason); r != "" {
			meta["reason"] = r
		}
		if err := s.audit(ctx, q, p, "memory.promote", "memory", m.ID, target.ID, meta); err != nil {
			return err
		}
		if err := s.audit(ctx, q, p, "memory.promote", "memory", src.ID, src.ProjectID, meta); err != nil {
			return err
		}
		if in.ArchiveSource {
			if _, err := s.mutateQ(ctx, q, p, src.ID, mutation{
				op: domain.OpArchive, reviewOp: "archive", perm: domain.PermUpdate,
				reason: "promoted to " + target.Name + " as " + m.ID,
				apply: func(m *domain.Memory) error {
					m.Status = domain.StatusArchived
					return nil
				},
			}); err != nil {
				return err
			}
		}
		newID, srcID = m.ID, src.ID
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := &PromoteResult{}
	if res.Memory, err = s.st.GetMemory(ctx, newID); err != nil {
		return nil, err
	}
	if res.Source, err = s.st.GetMemory(ctx, srcID); err != nil {
		return nil, err
	}
	if err := s.DecorateProvenance(ctx, p, res.Memory, res.Source); err != nil {
		return nil, err
	}
	return res, nil
}
