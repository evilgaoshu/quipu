package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

const agentCols = `id, user_id, name, harness, description, created_at, updated_at, disabled_at`

func scanAgent(sc interface{ Scan(...any) error }) (*domain.Agent, error) {
	var (
		a                domain.Agent
		created, updated string
		disabled         sql.NullString
	)
	if err := sc.Scan(&a.ID, &a.UserID, &a.Name, &a.Harness, &a.Description, &created, &updated, &disabled); err != nil {
		return nil, err
	}
	a.CreatedAt, a.UpdatedAt, a.DisabledAt = parseTS(created), parseTS(updated), parseNullTS(disabled)
	return &a, nil
}

// CreateAgent inserts an agent.
func (q *Q) CreateAgent(ctx context.Context, a *domain.Agent) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO agents (`+agentCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.UserID, a.Name, a.Harness, a.Description, ts(a.CreatedAt), ts(a.UpdatedAt), tsPtr(a.DisabledAt))
	return mapErr(err, "agent")
}

// GetAgent returns an agent by id.
func (q *Q) GetAgent(ctx context.Context, id string) (*domain.Agent, error) {
	a, err := scanAgent(q.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
	return a, mapErr(err, "agent")
}

// GetAgentByName returns a user's agent by name.
func (q *Q) GetAgentByName(ctx context.Context, userID, name string) (*domain.Agent, error) {
	a, err := scanAgent(q.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE user_id = ? AND name = ?`, userID, name))
	return a, mapErr(err, "agent")
}

// ListAgents returns agents of a user ("" for all users).
func (q *Q) ListAgents(ctx context.Context, userID string) ([]*domain.Agent, error) {
	query, args := `SELECT `+agentCols+` FROM agents`, []any{}
	if userID != "" {
		query += ` WHERE user_id = ?`
		args = append(args, userID)
	}
	rows, err := q.db.QueryContext(ctx, query+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, mapErr(err, "agent")
	}
	defer rows.Close()
	var out []*domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAgent saves name, harness, description and disabled_at.
func (q *Q) UpdateAgent(ctx context.Context, a *domain.Agent) error {
	res, err := q.db.ExecContext(ctx, `UPDATE agents SET name = ?, harness = ?, description = ?, updated_at = ?,
		disabled_at = ? WHERE id = ?`, a.Name, a.Harness, a.Description, ts(a.UpdatedAt), tsPtr(a.DisabledAt), a.ID)
	return mustAffect(res, err, "agent")
}

// DeleteAgent permanently deletes an agent. Its keys, grants and harness
// sessions go with it (ON DELETE CASCADE); memories keep their content and
// lose the source_agent_id/source_session_id links (ON DELETE SET NULL), and
// any session-backed excerpts from the deleted sessions are cleared so they
// cannot outlive the session transcript.
func (q *Q) DeleteAgent(ctx context.Context, id string) error {
	nowTS := ts(domain.Now())
	if _, err := q.db.ExecContext(ctx, `UPDATE memories
		SET source_excerpt = '', source_excerpt_expires_at = ?
		WHERE source_excerpt <> '' AND source_session_id IN (SELECT id FROM sessions WHERE agent_id = ?)`, nowTS, id); err != nil {
		return mapErr(err, "memory")
	}
	res, err := q.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
	return mustAffect(res, err, "agent")
}

// ---- API keys ----

const keyCols = `id, agent_id, name, prefix, created_at, last_used_at, expires_at, revoked_at`

func scanKey(sc interface{ Scan(...any) error }) (*domain.APIKey, error) {
	var (
		k                          domain.APIKey
		created                    string
		lastUsed, expires, revoked sql.NullString
	)
	if err := sc.Scan(&k.ID, &k.AgentID, &k.Name, &k.Prefix, &created, &lastUsed, &expires, &revoked); err != nil {
		return nil, err
	}
	k.CreatedAt = parseTS(created)
	k.LastUsedAt, k.ExpiresAt, k.RevokedAt = parseNullTS(lastUsed), parseNullTS(expires), parseNullTS(revoked)
	return &k, nil
}

// CreateAPIKey stores a key's metadata and hash (never the plaintext).
func (q *Q) CreateAPIKey(ctx context.Context, k *domain.APIKey, keyHash string) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO api_keys
		(id, agent_id, name, prefix, key_hash, created_at, last_used_at, expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.ID, k.AgentID, k.Name, k.Prefix, keyHash, ts(k.CreatedAt), tsPtr(k.LastUsedAt), tsPtr(k.ExpiresAt), tsPtr(k.RevokedAt))
	return mapErr(err, "api key")
}

// KeyAuth is everything needed to authenticate a request bearing a key.
type KeyAuth struct {
	Key   *domain.APIKey
	Agent *domain.Agent
	User  *domain.User
}

// GetKeyAuthByHash looks up a key by hash together with its agent and user.
func (q *Q) GetKeyAuthByHash(ctx context.Context, keyHash string) (*KeyAuth, error) {
	row := q.db.QueryRowContext(ctx, `SELECT
		k.id, k.agent_id, k.name, k.prefix, k.created_at, k.last_used_at, k.expires_at, k.revoked_at,
		a.id, a.user_id, a.name, a.harness, a.description, a.created_at, a.updated_at, a.disabled_at,
		u.id, u.username, u.display_name, COALESCE(u.email, ''), u.password_hash IS NOT NULL, u.is_admin,
		u.created_at, u.updated_at, u.disabled_at
		FROM api_keys k JOIN agents a ON a.id = k.agent_id JOIN users u ON u.id = a.user_id
		WHERE k.key_hash = ?`, keyHash)
	var (
		ka                                               KeyAuth
		k                                                domain.APIKey
		a                                                domain.Agent
		u                                                domain.User
		kCreated, aCreated, aUpdated, uCreated, uUpdated string
		kLast, kExp, kRev, aDis, uDis                    sql.NullString
	)
	err := row.Scan(&k.ID, &k.AgentID, &k.Name, &k.Prefix, &kCreated, &kLast, &kExp, &kRev,
		&a.ID, &a.UserID, &a.Name, &a.Harness, &a.Description, &aCreated, &aUpdated, &aDis,
		&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.HasPassword, &u.IsAdmin, &uCreated, &uUpdated, &uDis)
	if err != nil {
		return nil, mapErr(err, "api key")
	}
	k.CreatedAt, k.LastUsedAt, k.ExpiresAt, k.RevokedAt = parseTS(kCreated), parseNullTS(kLast), parseNullTS(kExp), parseNullTS(kRev)
	a.CreatedAt, a.UpdatedAt, a.DisabledAt = parseTS(aCreated), parseTS(aUpdated), parseNullTS(aDis)
	u.CreatedAt, u.UpdatedAt, u.DisabledAt = parseTS(uCreated), parseTS(uUpdated), parseNullTS(uDis)
	ka.Key, ka.Agent, ka.User = &k, &a, &u
	return &ka, nil
}

// GetAPIKey returns a key's metadata by id.
func (q *Q) GetAPIKey(ctx context.Context, id string) (*domain.APIKey, error) {
	k, err := scanKey(q.db.QueryRowContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE id = ?`, id))
	return k, mapErr(err, "api key")
}

// ListAPIKeys returns the keys of an agent.
func (q *Q) ListAPIKeys(ctx context.Context, agentID string) ([]*domain.APIKey, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE agent_id = ? ORDER BY created_at, id`, agentID)
	if err != nil {
		return nil, mapErr(err, "api key")
	}
	defer rows.Close()
	var out []*domain.APIKey
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// TouchAPIKey records the last use time.
func (q *Q) TouchAPIKey(ctx context.Context, id string, at time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, ts(at), id)
	return mapErr(err, "api key")
}

// RevokeAPIKey marks a key revoked (idempotent).
func (q *Q) RevokeAPIKey(ctx context.Context, id string, at time.Time) error {
	res, err := q.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, ts(at), id)
	return mustAffect(res, err, "api key")
}

// ---- grants ----

func scanGrant(sc interface{ Scan(...any) error }) (*domain.Grant, error) {
	var (
		g                       domain.Grant
		perms, created, updated string
	)
	if err := sc.Scan(&g.AgentID, &g.ProjectID, &perms, &created, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(perms), &g.Perms); err != nil {
		return nil, err
	}
	g.CreatedAt, g.UpdatedAt = parseTS(created), parseTS(updated)
	return &g, nil
}

// PutGrant creates or replaces a grant.
func (q *Q) PutGrant(ctx context.Context, g *domain.Grant) error {
	perms, err := toJSON(g.Perms)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO grants (agent_id, project_id, perms, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (agent_id, project_id) DO UPDATE SET perms = excluded.perms, updated_at = excluded.updated_at`,
		g.AgentID, g.ProjectID, perms, ts(g.CreatedAt), ts(g.UpdatedAt))
	return mapErr(err, "grant")
}

// DeleteGrant removes a grant.
func (q *Q) DeleteGrant(ctx context.Context, agentID, projectID string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM grants WHERE agent_id = ? AND project_id = ?`, agentID, projectID)
	return mustAffect(res, err, "grant")
}

// GetGrant returns a grant; ok is false if none exists.
func (q *Q) GetGrant(ctx context.Context, agentID, projectID string) (*domain.Grant, bool, error) {
	g, err := scanGrant(q.db.QueryRowContext(ctx, `SELECT agent_id, project_id, perms, created_at, updated_at
		FROM grants WHERE agent_id = ? AND project_id = ?`, agentID, projectID))
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, mapErr(err, "grant")
	}
	return g, true, nil
}

// ListGrants returns grants of an agent ("" for all) and/or of a project ("" for all).
func (q *Q) ListGrants(ctx context.Context, agentID, projectID string) ([]*domain.Grant, error) {
	query := `SELECT agent_id, project_id, perms, created_at, updated_at FROM grants WHERE 1 = 1`
	var args []any
	if agentID != "" {
		query += ` AND agent_id = ?`
		args = append(args, agentID)
	}
	if projectID != "" {
		query += ` AND project_id = ?`
		args = append(args, projectID)
	}
	rows, err := q.db.QueryContext(ctx, query+` ORDER BY agent_id, project_id`, args...)
	if err != nil {
		return nil, mapErr(err, "grant")
	}
	defer rows.Close()
	var out []*domain.Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
