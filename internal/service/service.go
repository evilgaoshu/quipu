// Package service implements Quipu's use cases on top of the store, enforcing
// authorization (internal/authz) and policy (trust, review). REST handlers,
// MCP tools, the CLI and background jobs all go through these services, so
// permission checks live in exactly one place.
//
// Every method takes the acting *domain.Principal. Use domain.SystemPrincipal
// only for trusted internal callers (CLI bootstrap, jobs).
package service

import (
	"context"
	"log/slog"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Services bundles the domain services.
type Services struct {
	Users    *UserService
	Projects *ProjectService
	Memories *MemoryService
	Agents   *AgentService
	Grants   *GrantService
	Reviews  *ReviewService
	Sessions *SessionService
	MFA      *MFAService
}

// New wires the services.
func New(st *store.Store, az *authz.Authorizer, log *slog.Logger) *Services {
	if log == nil {
		log = slog.Default()
	}
	b := base{st: st, az: az, log: log}
	users := &UserService{base: b}
	memories := &MemoryService{base: b}
	memories.names = users.ActorNames
	mfa := newMFAService(b)
	return &Services{
		Users:    users,
		Projects: &ProjectService{base: b},
		Memories: memories,
		Agents:   &AgentService{base: b},
		Grants:   &GrantService{base: b},
		Reviews:  &ReviewService{base: b, mem: memories},
		Sessions: &SessionService{base: b, users: users, mfa: mfa},
		MFA:      mfa,
	}
}

type base struct {
	st  *store.Store
	az  *authz.Authorizer
	log *slog.Logger
}

func (b base) audit(ctx context.Context, q *store.Q, p *domain.Principal, action, targetType, targetID, projectID string, meta map[string]any) error {
	return q.InsertAudit(ctx, &store.AuditEntry{
		Actor:      p.Actor(),
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		ProjectID:  projectID,
		Meta:       meta,
	})
}

func requirePrincipal(p *domain.Principal) error {
	if p == nil || p.Type == "" {
		return domain.Unauthenticatedf("authentication required")
	}
	return nil
}

func requireUser(p *domain.Principal) error {
	if err := requirePrincipal(p); err != nil {
		return err
	}
	if p.Type == domain.ActorAgent {
		return domain.Forbiddenf("this operation requires a user, not an agent")
	}
	return nil
}
