package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// API key format: "qp_" + 43 base62 characters (32 random bytes).
const (
	KeyPrefix       = "qp_"
	keyRandomBytes  = 32
	keyBodyLen      = 43 // ceil(256 / log2(62))
	keyDisplayChars = 12 // stored, non-secret prefix: "qp_" + 9 chars
	touchInterval   = time.Minute
)

// AgentService manages agents and their API keys, and authenticates keys.
type AgentService struct{ base }

// CreateAgentInput describes a new agent.
type CreateAgentInput struct {
	// UserID owns the agent; defaults to the principal's user. Only the system
	// principal may create agents for another user.
	UserID      string `json:"user_id,omitempty"`
	Name        string `json:"name"`
	Harness     string `json:"harness"`
	Description string `json:"description"`
}

// Create creates an agent. Only users (or the system) can create agents.
func (s *AgentService) Create(ctx context.Context, p *domain.Principal, in CreateAgentInput) (*domain.Agent, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	owner := in.UserID
	if owner == "" {
		owner = p.UserID
	}
	if owner != p.UserID && p.Type != domain.ActorSystem {
		return nil, domain.Forbiddenf("cannot create agents for another user")
	}
	if owner == "" {
		return nil, domain.Invalidf("agent owner is required")
	}
	name, err := domain.ValidateName("agent", in.Name)
	if err != nil {
		return nil, err
	}
	now := domain.Now()
	a := &domain.Agent{
		ID:          domain.NewID(),
		UserID:      owner,
		Name:        name,
		Harness:     strings.TrimSpace(in.Harness),
		Description: strings.TrimSpace(in.Description),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if _, err := q.GetUser(ctx, owner); err != nil {
			return err
		}
		if err := q.CreateAgent(ctx, a); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "agent.create", "agent", a.ID, "", map[string]any{"name": a.Name})
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// Get returns an agent visible to the principal (its owner, the agent itself,
// or the system).
func (s *AgentService) Get(ctx context.Context, p *domain.Principal, id string) (*domain.Agent, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	a, err := s.st.GetAgent(ctx, id)
	if err != nil {
		return nil, err
	}
	if !canSeeAgent(p, a) {
		return nil, domain.NotFoundf("agent not found")
	}
	return a, nil
}

// Find resolves an agent by id or by name among the principal's agents.
func (s *AgentService) Find(ctx context.Context, p *domain.Principal, ref string) (*domain.Agent, error) {
	if a, err := s.Get(ctx, p, ref); err == nil {
		return a, nil
	}
	if p.UserID == "" {
		return nil, domain.NotFoundf("agent %q not found", ref)
	}
	a, err := s.st.GetAgentByName(ctx, p.UserID, ref)
	if err != nil || !canSeeAgent(p, a) {
		return nil, domain.NotFoundf("agent %q not found", ref)
	}
	return a, nil
}

func canSeeAgent(p *domain.Principal, a *domain.Agent) bool {
	switch p.Type {
	case domain.ActorSystem:
		return true
	case domain.ActorUser:
		return a.UserID == p.UserID
	case domain.ActorAgent:
		return a.ID == p.AgentID
	}
	return false
}

// List returns the principal's agents (all agents for the system principal).
func (s *AgentService) List(ctx context.Context, p *domain.Principal) ([]*domain.Agent, error) {
	if err := requirePrincipal(p); err != nil {
		return nil, err
	}
	switch p.Type {
	case domain.ActorSystem:
		return s.st.ListAgents(ctx, "")
	case domain.ActorAgent:
		a, err := s.st.GetAgent(ctx, p.AgentID)
		if err != nil {
			return nil, err
		}
		return []*domain.Agent{a}, nil
	default:
		return s.st.ListAgents(ctx, p.UserID)
	}
}

// SetDisabled disables or re-enables an agent (all its keys stop working).
func (s *AgentService) SetDisabled(ctx context.Context, p *domain.Principal, id string, disabled bool) (*domain.Agent, error) {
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
		now := domain.Now()
		if disabled && a.DisabledAt == nil {
			a.DisabledAt = &now
		} else if !disabled {
			a.DisabledAt = nil
		}
		a.UpdatedAt = now
		if err := q.UpdateAgent(ctx, a); err != nil {
			return err
		}
		out = a
		action := "agent.enable"
		if disabled {
			action = "agent.disable"
		}
		return s.audit(ctx, q, p, action, "agent", a.ID, "", nil)
	})
	return out, err
}

// CreateKeyInput describes a new API key.
type CreateKeyInput struct {
	Name      string     `json:"name"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// CreateKey issues a new API key for an agent. The plaintext key is returned
// exactly once; only its SHA-256 hash is stored.
func (s *AgentService) CreateKey(ctx context.Context, p *domain.Principal, agentID string, in CreateKeyInput) (*domain.APIKey, string, error) {
	if err := requireUser(p); err != nil {
		return nil, "", err
	}
	plaintext, err := GenerateKey()
	if err != nil {
		return nil, "", err
	}
	now := domain.Now()
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return nil, "", domain.InvalidFieldf("expires_at", "expires_at must be in the future")
	}
	k := &domain.APIKey{
		ID:        domain.NewID(),
		AgentID:   agentID,
		Name:      strings.TrimSpace(in.Name),
		Prefix:    plaintext[:keyDisplayChars],
		CreatedAt: now,
		ExpiresAt: in.ExpiresAt,
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		a, err := q.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("agent not found")
		}
		if err := q.CreateAPIKey(ctx, k, HashKey(plaintext)); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "api_key.create", "api_key", k.ID, "", map[string]any{"agent_id": agentID, "prefix": k.Prefix})
	})
	if err != nil {
		return nil, "", err
	}
	return k, plaintext, nil
}

// ListKeys lists an agent's keys (metadata only). Users only.
func (s *AgentService) ListKeys(ctx context.Context, p *domain.Principal, agentID string) ([]*domain.APIKey, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if _, err := s.Get(ctx, p, agentID); err != nil {
		return nil, err
	}
	return s.st.ListAPIKeys(ctx, agentID)
}

// RevokeKey revokes a key. Revocation is immediate. Only the owning user
// (or the system) can revoke; agents never manage keys.
func (s *AgentService) RevokeKey(ctx context.Context, p *domain.Principal, keyID string) error {
	return s.revokeKey(ctx, p, "", keyID)
}

// RevokeAgentKey revokes a key that must belong to agentID.
func (s *AgentService) RevokeAgentKey(ctx context.Context, p *domain.Principal, agentID, keyID string) error {
	return s.revokeKey(ctx, p, agentID, keyID)
}

func (s *AgentService) revokeKey(ctx context.Context, p *domain.Principal, agentID, keyID string) error {
	if err := requireUser(p); err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		k, err := q.GetAPIKey(ctx, keyID)
		if err != nil {
			return err
		}
		if agentID != "" && k.AgentID != agentID {
			return domain.NotFoundf("api key not found")
		}
		a, err := q.GetAgent(ctx, k.AgentID)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("api key not found")
		}
		if err := q.RevokeAPIKey(ctx, keyID, domain.Now()); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "api_key.revoke", "api_key", keyID, "", map[string]any{"agent_id": a.ID})
	})
}

// Authenticate resolves a bearer token to an agent principal. All failures
// return domain.ErrUnauthenticated with a message safe to show the caller.
func (s *AgentService) Authenticate(ctx context.Context, token string) (*domain.Principal, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, KeyPrefix) || len(token) < keyDisplayChars || len(token) > 128 {
		return nil, domain.Unauthenticatedf("malformed API key")
	}
	ka, err := s.st.GetKeyAuthByHash(ctx, HashKey(token))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.Unauthenticatedf("invalid API key")
	}
	if err != nil {
		return nil, err
	}
	now := domain.Now()
	switch {
	case ka.Key.RevokedAt != nil:
		return nil, domain.Unauthenticatedf("API key has been revoked")
	case ka.Key.ExpiresAt != nil && !now.Before(*ka.Key.ExpiresAt):
		return nil, domain.Unauthenticatedf("API key has expired")
	case ka.Agent.DisabledAt != nil:
		return nil, domain.Unauthenticatedf("agent is disabled")
	case ka.User.DisabledAt != nil:
		return nil, domain.Unauthenticatedf("user is disabled")
	}
	// Record usage at most once per touchInterval to keep the hot path read-only.
	if ka.Key.LastUsedAt == nil || now.Sub(*ka.Key.LastUsedAt) >= touchInterval {
		if err := s.st.TouchAPIKey(ctx, ka.Key.ID, now); err != nil {
			s.log.Warn("record api key use", "key_id", ka.Key.ID, "err", err)
		}
	}
	return &domain.Principal{
		Type:      domain.ActorAgent,
		UserID:    ka.User.ID,
		Username:  ka.User.Username,
		IsAdmin:   ka.User.IsAdmin,
		AgentID:   ka.Agent.ID,
		AgentName: ka.Agent.Name,
		KeyID:     ka.Key.ID,
	}, nil
}

// GenerateKey returns a new random API key.
func GenerateKey() (string, error) {
	b := make([]byte, keyRandomBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	body := new(big.Int).SetBytes(b).Text(62)
	if len(body) < keyBodyLen {
		body = strings.Repeat("0", keyBodyLen-len(body)) + body
	}
	return KeyPrefix + body, nil
}

// HashKey returns the lowercase hex SHA-256 of a key. Keys are high-entropy
// random strings, so a fast hash is appropriate (design §6).
func HashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// GrantService manages agent grants.
type GrantService struct{ base }

// Put sets the agent's permissions on a project (replacing any previous
// grant). Only the agent's owner may do this, and only on projects where the
// owner has a role at all: personal projects of the owner, or team projects
// of teams the owner belongs to. The stored grant may exceed the owner's
// role; the effective permission is always the intersection.
func (s *GrantService) Put(ctx context.Context, p *domain.Principal, agentID, projectID string, perms domain.Perm) (*domain.Grant, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if perms&^domain.PermValid != 0 {
		return nil, domain.Invalidf("unknown permission bits")
	}
	var out *domain.Grant
	err := s.st.InTx(ctx, func(q *store.Q) error {
		a, err := q.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("agent not found")
		}
		proj, err := q.GetProject(ctx, projectID)
		if err != nil {
			return err
		}
		owner := &domain.Principal{Type: domain.ActorUser, UserID: a.UserID}
		in, err := s.az.Input(ctx, owner, proj)
		if err != nil {
			return err
		}
		if !authz.CanBeGranted(in) {
			return domain.Forbiddenf("project %q cannot be granted to this agent: its owner has no role on it", proj.Name)
		}
		now := domain.Now()
		g := &domain.Grant{AgentID: agentID, ProjectID: projectID, Perms: perms, CreatedAt: now, UpdatedAt: now}
		if prev, ok, err := q.GetGrant(ctx, agentID, projectID); err != nil {
			return err
		} else if ok {
			g.CreatedAt = prev.CreatedAt
		}
		if err := q.PutGrant(ctx, g); err != nil {
			return err
		}
		out = g
		return s.audit(ctx, q, p, "grant.put", "agent", agentID, projectID, map[string]any{"perms": perms.Strings()})
	})
	return out, err
}

// Delete removes a grant.
func (s *GrantService) Delete(ctx context.Context, p *domain.Principal, agentID, projectID string) error {
	if err := requireUser(p); err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		a, err := q.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		if !canSeeAgent(p, a) {
			return domain.NotFoundf("agent not found")
		}
		if err := q.DeleteGrant(ctx, agentID, projectID); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "grant.delete", "agent", agentID, projectID, nil)
	})
}

// GrantView is a grant together with the effective permissions it yields.
type GrantView struct {
	domain.Grant
	Effective domain.Perm `json:"effective"`
}

// List returns an agent's grants with effective permissions. Users only.
func (s *GrantService) List(ctx context.Context, p *domain.Principal, agentID string) ([]GrantView, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	a, err := s.st.GetAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if !canSeeAgent(p, a) {
		return nil, domain.NotFoundf("agent not found")
	}
	gs, err := s.st.ListGrants(ctx, agentID, "")
	if err != nil {
		return nil, err
	}
	agentP := &domain.Principal{Type: domain.ActorAgent, UserID: a.UserID, AgentID: a.ID}
	out := make([]GrantView, 0, len(gs))
	for _, g := range gs {
		proj, err := s.st.GetProject(ctx, g.ProjectID)
		if err != nil {
			return nil, err
		}
		in, err := s.az.Input(ctx, agentP, proj)
		if err != nil {
			return nil, err
		}
		in.AgentDisabled = a.DisabledAt != nil
		out = append(out, GrantView{Grant: *g, Effective: authz.Effective(in)})
	}
	return out, nil
}
