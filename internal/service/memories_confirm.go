package service

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

// Confirm marks a memory as confirmed by a person (trust=human) without
// changing it, recording a "confirm" version. Only users can confirm; it
// requires update permission. Confirming an already human memory is a no-op.
// Pending memories are confirmed by approving their review instead.
func (s *MemoryService) Confirm(ctx context.Context, p *domain.Principal, id, reason string) (*domain.Memory, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	m, err := s.st.GetMemory(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.requireOnMemory(ctx, p, m, domain.PermUpdate); err != nil {
		return nil, err
	}
	if m.Trust == domain.TrustHuman {
		if err := s.DecorateProvenance(ctx, p, m); err != nil {
			return nil, err
		}
		return m, nil
	}
	res, err := s.mutate(ctx, p, id, mutation{
		op: domain.OpConfirm, reviewOp: "update", perm: domain.PermUpdate, reason: reason,
		apply: func(m *domain.Memory) error {
			switch m.Status {
			case domain.StatusPending:
				return domain.Conflictf("memory is pending review; approve the review instead")
			case domain.StatusDeleted:
				return domain.Conflictf("memory is deleted; restore it first")
			}
			return nil // mutate sets trust=human for users
		},
	})
	if err != nil {
		return nil, err
	}
	return res.Memory, nil
}

// FindDuplicate returns an active or pending memory in the project whose
// content is identical to content (ignoring case and whitespace), or nil.
// Callers without read permission on the project always get nil, so the
// check cannot be used to probe content they may not read.
func (s *MemoryService) FindDuplicate(ctx context.Context, p *domain.Principal, projectID, content string) (*domain.Memory, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	// Compare with what Create would store (secrets redacted).
	content, _ = secrets.Redact(content)
	content, err := domain.NormalizeContent(content)
	if err != nil {
		return nil, err
	}
	proj, err := s.st.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	eff, err := s.az.Effective(ctx, p, proj)
	if err != nil {
		return nil, err
	}
	if !eff.Has(domain.PermRead) {
		return nil, nil
	}
	ms, err := s.st.FindMemoryByHash(ctx, projectID, domain.ContentHash(content))
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if m.Status == domain.StatusActive || m.Status == domain.StatusPending {
			if err := s.DecorateProvenance(ctx, p, m); err != nil {
				return nil, err
			}
			return m, nil
		}
	}
	return nil, nil
}
