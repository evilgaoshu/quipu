package service

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/poison"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
)

// ProposeInput is a change suggested by automatic extraction for an
// existing memory. Nothing is applied: the change waits in the review queue.
type ProposeInput struct {
	// Op is "update" or "archive".
	Op string
	// Content is the proposed full content (update).
	Content string
	// Reason is shown to the reviewer.
	Reason string
	// SessionID links the review to the harness session (sessions.id).
	SessionID string
}

// Propose queues a change to an existing memory for human review, whatever
// the memory's trust level. Automatic extraction never edits memories
// directly: a contradiction found in a session becomes a review item. The
// principal needs update permission on the memory's project.
func (s *MemoryService) Propose(ctx context.Context, p *domain.Principal, id string, in ProposeInput) (*MutationResult, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	proposed := map[string]any{}
	var (
		redacted        []string
		proposedContent string
	)
	switch in.Op {
	case "update":
		raw := in.Content
		redacted = secrets.RedactAll(&raw)
		c, err := domain.NormalizeContent(raw)
		if err != nil {
			return nil, err
		}
		proposedContent = c
		proposed["content"] = c
	case "archive":
		proposed["status"] = domain.StatusArchived
	default:
		return nil, domain.Invalidf("propose: op %q: want update|archive", in.Op)
	}
	res := &MutationResult{Redacted: redacted}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		m, err := q.GetMemory(ctx, id)
		if err != nil {
			return err
		}
		if m.Status == domain.StatusDeleted {
			return domain.NotFoundf("memory not found")
		}
		proj, err := s.requireProjectOnMemoryQ(ctx, q, p, m, domain.PermUpdate)
		if err != nil {
			return err
		}
		policy := proj.Settings.Policy(proj.Kind)
		reviewReason := in.Reason
		fields := sortedKeys(proposed)
		var poisonRules, poisonCats []string
		if in.Op == "update" && policy.PoisonDefense != domain.PoisonDefenseOff {
			if fs := poison.Scan(proposedContent); len(fs) > 0 {
				poisonRules = poison.Rules(fs)
				poisonCats = poison.CategoryStrings(fs)
				res.PoisonFlags = poisonRules
				proposed["poison_flags"] = poisonRules
				proposed["poison_categories"] = poisonCats
				reviewReason = appendReasonNote(reviewReason, poison.Summary(fs))
			}
		}
		markSignals(proposed)
		rv, err := s.queueReview(ctx, q, p, m, in.Op, proposed, reviewReason, in.SessionID)
		if err != nil {
			return err
		}
		res.Memory, res.Review = m, rv
		meta := map[string]any{"memory_id": m.ID, "action": in.Op, "base_version": m.Version, "fields": fields, "proposed_by": "extraction"}
		if len(poisonRules) > 0 {
			meta["poison_flags"] = poisonRules
			meta["poison_categories"] = poisonCats
			meta["poison_action"] = string(policy.PoisonDefense)
		}
		if r := auditReason(reviewReason); r != "" {
			meta["reason"] = r
		}
		if in.SessionID != "" {
			meta["session_id"] = in.SessionID
		}
		if len(redacted) > 0 {
			meta["redactions"] = redacted
		}
		return s.audit(ctx, q, p, "review.create", "review", rv.ID, m.ProjectID, meta)
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
