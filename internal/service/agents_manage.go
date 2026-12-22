package service

import (
	"context"
	"strings"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// UpdateAgentInput holds optional changes (nil = unchanged).
type UpdateAgentInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Harness     *string `json:"harness,omitempty"`
	// Disabled disables (true) or re-enables (false) the agent; all its keys
	// stop working while disabled.
	Disabled *bool `json:"disabled,omitempty"`
}

// Update changes an agent. Only its owner (or the system) may.
func (s *AgentService) Update(ctx context.Context, p *domain.Principal, id string, in UpdateAgentInput) (*domain.Agent, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	var out *domain.Agent
	err := s.st.InTx(ctx, func(q *store.Q) error {
		a, err := q.GetAgent(ctx, id)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("agent not found")
		}
		changed := map[string]any{}
		if in.Name != nil {
			name, err := domain.ValidateName("agent", *in.Name)
			if err != nil {
				return err
			}
			a.Name, changed["name"] = name, name
		}
		if in.Description != nil {
			a.Description = strings.TrimSpace(*in.Description)
			changed["description"] = true
		}
		if in.Harness != nil {
			a.Harness = strings.TrimSpace(*in.Harness)
			changed["harness"] = a.Harness
		}
		now := domain.Now()
		if in.Disabled != nil {
			if *in.Disabled && a.DisabledAt == nil {
				a.DisabledAt = &now
			} else if !*in.Disabled {
				a.DisabledAt = nil
			}
			changed["disabled"] = *in.Disabled
		}
		if len(changed) == 0 {
			return domain.Invalidf("nothing to update")
		}
		a.UpdatedAt = now
		if err := q.UpdateAgent(ctx, a); err != nil {
			return err
		}
		out = a
		return s.audit(ctx, q, p, "agent.update", "agent", a.ID, "", changed)
	})
	return out, err
}

// Delete permanently deletes an agent with its keys, grants and harness
// sessions. Memories it wrote stay (their source agent link is cleared).
func (s *AgentService) Delete(ctx context.Context, p *domain.Principal, id string) error {
	if err := requireUser(p); err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		a, err := q.GetAgent(ctx, id)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("agent not found")
		}
		if err := q.DeleteAgent(ctx, id); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "agent.delete", "agent", id, "", map[string]any{"name": a.Name})
	})
}

// SessionContext returns the harness session the calling agent recorded
// under the harness's own session id (repo, branch, cwd), or nil if none.
// Only agents have harness sessions.
func (s *AgentService) SessionContext(ctx context.Context, p *domain.Principal, externalID string) (*store.HarnessSessionContext, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	if !p.IsAgent() || strings.TrimSpace(externalID) == "" {
		return nil, nil
	}
	h, ok, err := s.st.LookupHarnessSession(ctx, p.AgentID, strings.TrimSpace(externalID))
	if err != nil || !ok {
		return nil, err
	}
	return h, nil
}

// GrantInput is one entry of a grant set.
type GrantInput struct {
	ProjectID string      `json:"project_id"`
	Perms     domain.Perm `json:"perms"`
}

// Replace sets the agent's complete grant set: listed projects get exactly
// the given permissions (an empty list keeps a grant row with no
// permissions), unlisted grants are removed. Same rules as Put.
func (s *GrantService) Replace(ctx context.Context, p *domain.Principal, agentID string, in []GrantInput) ([]GrantView, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, g := range in {
		if strings.TrimSpace(g.ProjectID) == "" {
			return nil, domain.Invalidf("project_id is required")
		}
		if seen[g.ProjectID] {
			return nil, domain.Invalidf("project %s is listed twice", g.ProjectID)
		}
		seen[g.ProjectID] = true
		if g.Perms&^domain.PermValid != 0 {
			return nil, domain.Invalidf("unknown permission bits")
		}
	}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		a, err := q.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("agent not found")
		}
		owner := &domain.Principal{Type: domain.ActorUser, UserID: a.UserID}
		existing, err := q.ListGrants(ctx, agentID, "")
		if err != nil {
			return err
		}
		prev := map[string]*domain.Grant{}
		for _, g := range existing {
			prev[g.ProjectID] = g
		}
		now := domain.Now()
		for _, gi := range in {
			proj, err := q.GetProject(ctx, gi.ProjectID)
			if err != nil {
				return err
			}
			azIn, err := s.az.Input(ctx, owner, proj)
			if err != nil {
				return err
			}
			if !authz.CanBeGranted(azIn) {
				if old := prev[gi.ProjectID]; old == nil {
					// Do not reveal projects the owner cannot see.
					return domain.NotFoundf("project %s not found", gi.ProjectID)
				}
				return domain.Forbiddenf("project %q cannot be granted to this agent: its owner has no role on it", proj.Name)
			}
			g := &domain.Grant{AgentID: agentID, ProjectID: gi.ProjectID, Perms: gi.Perms, CreatedAt: now, UpdatedAt: now}
			if old := prev[gi.ProjectID]; old != nil {
				g.CreatedAt = old.CreatedAt
			}
			if err := q.PutGrant(ctx, g); err != nil {
				return err
			}
		}
		removed := []string{}
		for pid := range prev {
			if !seen[pid] {
				if err := q.DeleteGrant(ctx, agentID, pid); err != nil {
					return err
				}
				removed = append(removed, pid)
			}
		}
		grants := make([]map[string]any, 0, len(in))
		for _, gi := range in {
			grants = append(grants, map[string]any{"project_id": gi.ProjectID, "perms": gi.Perms.Strings()})
		}
		return s.audit(ctx, q, p, "grant.replace", "agent", agentID, "", map[string]any{"grants": grants, "removed": removed})
	})
	if err != nil {
		return nil, err
	}
	return s.List(ctx, p, agentID)
}
