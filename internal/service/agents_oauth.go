package service

import (
	"context"
	"errors"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Owned returns an agent the principal manages: its owning user (or the
// system). Agents never manage themselves (this backs the OAuth grant
// management endpoints).
func (s *AgentService) Owned(ctx context.Context, p *domain.Principal, id string) (*domain.Agent, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	return s.Get(ctx, p, id)
}

// RevokeByPlaintext revokes the API key given in plaintext (OAuth token
// revocation, RFC 7009, used by `quipu logout`). Whoever holds a key may
// revoke it; the agent is recorded as the actor. Unknown, revoked or
// malformed keys are ignored, as RFC 7009 requires.
func (s *AgentService) RevokeByPlaintext(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, KeyPrefix) || len(key) > 128 {
		return nil
	}
	ka, err := s.st.GetKeyAuthByHash(ctx, HashKey(key))
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if ka.Key.RevokedAt != nil {
		return nil
	}
	actor := &domain.Principal{Type: domain.ActorAgent, UserID: ka.User.ID, AgentID: ka.Agent.ID}
	return s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.RevokeAPIKey(ctx, ka.Key.ID, domain.Now()); err != nil {
			return err
		}
		return s.audit(ctx, q, actor, "api_key.revoke", "api_key", ka.Key.ID, "",
			map[string]any{"agent_id": ka.Agent.ID, "via": "oauth_revoke"})
	})
}
