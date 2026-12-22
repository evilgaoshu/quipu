package authz

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// CanReadSessionOwner reports whether p may read a harness session belonging
// to agentID (whose owning user is ownerUserID).
//
// This matches GET /v1/sessions/{id}:
//   - ActorSystem may read any session;
//   - ActorUser may read sessions of agents they own;
//   - ActorAgent may read only its own sessions.
func CanReadSessionOwner(p *domain.Principal, agentID, ownerUserID string) bool {
	if p == nil {
		return false
	}
	switch p.Type {
	case domain.ActorSystem:
		return true
	case domain.ActorUser:
		return p.UserID != "" && p.UserID == ownerUserID
	case domain.ActorAgent:
		return p.AgentID != "" && p.AgentID == agentID
	default:
		return false
	}
}

// ReadableSessions returns the subset of sessionIDs that exist and that p is
// allowed to read. Runs a single batch store query (no N+1).
func (a *Authorizer) ReadableSessions(ctx context.Context, p *domain.Principal, sessionIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if p == nil || len(sessionIDs) == 0 {
		return out, nil
	}
	seen := make(map[string]bool, len(sessionIDs))
	unique := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return out, nil
	}
	owners, err := a.st.SessionOwners(ctx, unique)
	if err != nil {
		return nil, err
	}
	for id, own := range owners {
		if CanReadSessionOwner(p, own.AgentID, own.OwnerUserID) {
			out[id] = true
		}
	}
	return out, nil
}

// CanReadSession reports whether p is allowed to read sessionID.
func (a *Authorizer) CanReadSession(ctx context.Context, p *domain.Principal, sessionID string) (bool, error) {
	if sessionID == "" {
		return false, nil
	}
	m, err := a.ReadableSessions(ctx, p, []string{sessionID})
	if err != nil {
		return false, err
	}
	return m[sessionID], nil
}

// SessionSummaryInput holds the inputs for CanReadSessionSummary.
type SessionSummaryInput struct {
	// Principal is the caller's principal (nil is denied).
	Principal *domain.Principal

	// SessionAgentID is the agent that produced the session.
	SessionAgentID string
	// SessionOwnerUserID is the user who owns SessionAgentID.
	SessionOwnerUserID string
	// SessionProjectID is the project the session belongs to; "" if unbound.
	SessionProjectID string

	// UserDisabled and AgentDisabled report whether the calling user or agent
	// is disabled.
	UserDisabled  bool
	AgentDisabled bool

	// ProjectPerms is the caller agent's effective permissions on
	// SessionProjectID (from Effective). Principal.PermCap is intersected as
	// defense in depth. Ignored when SessionProjectID is "".
	ProjectPerms domain.Perm
}

// CanReadSessionSummary reports whether the caller may read a session summary.
// Raw session transcripts remain governed by CanReadSessionOwner and are never
// affected by PermSessions.
func CanReadSessionSummary(in SessionSummaryInput) bool {
	p := in.Principal
	if p == nil {
		return false
	}
	switch p.Type {
	case domain.ActorSystem:
		return true
	case domain.ActorUser:
		if in.UserDisabled {
			return false
		}
		return p.UserID != "" && p.UserID == in.SessionOwnerUserID
	case domain.ActorAgent:
		if in.UserDisabled || in.AgentDisabled {
			return false
		}
		if p.UserID == "" || p.UserID != in.SessionOwnerUserID || p.AgentID == "" {
			return false
		}
		if p.AgentID == in.SessionAgentID {
			return true
		}
		if in.SessionProjectID == "" {
			return false
		}
		return in.ProjectPerms.Intersect(p.PermCap()).Has(domain.PermRead | domain.PermSessions)
	default:
		return false
	}
}
