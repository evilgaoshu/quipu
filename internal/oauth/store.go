package oauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Repository code for the tables of 0070_oauth.sql. This package owns them
// (store.Q.Exec / Query / QueryRow are exposed for that).

// Client kinds.
const (
	KindBuiltin          = "builtin"
	KindDynamic          = "dynamic"
	KindMetadataDocument = "metadata_document"
)

// Client is a registered OAuth client.
type Client struct {
	ID                      string    `json:"client_id"`
	Kind                    string    `json:"kind"`
	Name                    string    `json:"client_name"`
	ClientURI               string    `json:"client_uri,omitempty"`
	RedirectURIs            []string  `json:"redirect_uris"`
	GrantTypes              []string  `json:"grant_types"`
	TokenEndpointAuthMethod string    `json:"token_endpoint_auth_method"`
	SoftwareID              string    `json:"software_id,omitempty"`
	SoftwareVersion         string    `json:"software_version,omitempty"`
	CreatedAt               time.Time `json:"created_at"`
	UpdatedAt               time.Time `json:"updated_at"`
	secretHash              string
	createdIP               string
}

// DisplayName is the name shown to users.
func (c *Client) DisplayName() string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID
}

func ts(t time.Time) string { return store.FormatTime(t) }

func tsPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return store.FormatTime(*t)
}

func parseTS(s string) time.Time {
	t, _ := store.ParseTime(s)
	return t
}

func parseNull(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTS(ns.String)
	return &t
}

func notFound(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NotFoundf("%s not found", what)
	}
	return err
}

const clientCols = `id, kind, name, client_uri, redirect_uris, grant_types, token_endpoint_auth_method, secret_hash,
	software_id, software_version, created_ip, created_at, updated_at`

func scanClient(sc interface{ Scan(...any) error }) (*Client, error) {
	var (
		c                 Client
		redirects, grants string
		secret            sql.NullString
		created, updated  string
	)
	if err := sc.Scan(&c.ID, &c.Kind, &c.Name, &c.ClientURI, &redirects, &grants, &c.TokenEndpointAuthMethod, &secret,
		&c.SoftwareID, &c.SoftwareVersion, &c.createdIP, &created, &updated); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(redirects), &c.RedirectURIs)
	_ = json.Unmarshal([]byte(grants), &c.GrantTypes)
	c.secretHash = secret.String
	c.CreatedAt, c.UpdatedAt = parseTS(created), parseTS(updated)
	return &c, nil
}

func getClient(ctx context.Context, q *store.Q, id string) (*Client, error) {
	c, err := scanClient(q.QueryRow(ctx, `SELECT `+clientCols+` FROM oauth_clients WHERE id = ?`, id))
	return c, notFound(err, "client")
}

// putClient inserts or replaces a client (metadata documents are refreshed).
func putClient(ctx context.Context, q *store.Q, c *Client) error {
	redirects, _ := json.Marshal(c.RedirectURIs)
	grants, _ := json.Marshal(c.GrantTypes)
	var secret any
	if c.secretHash != "" {
		secret = c.secretHash
	}
	_, err := q.Exec(ctx, `INSERT INTO oauth_clients (`+clientCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, client_uri = excluded.client_uri,
			redirect_uris = excluded.redirect_uris, grant_types = excluded.grant_types,
			token_endpoint_auth_method = excluded.token_endpoint_auth_method,
			software_id = excluded.software_id, software_version = excluded.software_version,
			updated_at = excluded.updated_at`,
		c.ID, c.Kind, c.Name, c.ClientURI, string(redirects), string(grants), c.TokenEndpointAuthMethod, secret,
		c.SoftwareID, c.SoftwareVersion, c.createdIP, ts(c.CreatedAt), ts(c.UpdatedAt))
	return err
}

// Grant is a user's consent for a client, mapped to an agent.
type Grant struct {
	ID          string
	ClientID    string
	UserID      string
	AgentID     string
	Scope       string
	Resource    string
	RedirectURI string
	CreatedAt   time.Time
	LastUsedAt  *time.Time
	KeyIssuedAt *time.Time
	RevokedAt   *time.Time
}

const grantCols = `id, client_id, user_id, agent_id, scope, resource, redirect_uri, created_at, last_used_at, key_issued_at, revoked_at`

func scanGrant(sc interface{ Scan(...any) error }) (*Grant, error) {
	var (
		g                    Grant
		created              string
		used, keyAt, revoked sql.NullString
	)
	if err := sc.Scan(&g.ID, &g.ClientID, &g.UserID, &g.AgentID, &g.Scope, &g.Resource, &g.RedirectURI,
		&created, &used, &keyAt, &revoked); err != nil {
		return nil, err
	}
	g.CreatedAt = parseTS(created)
	g.LastUsedAt, g.KeyIssuedAt, g.RevokedAt = parseNull(used), parseNull(keyAt), parseNull(revoked)
	return &g, nil
}

func getGrant(ctx context.Context, q *store.Q, id string) (*Grant, error) {
	g, err := scanGrant(q.QueryRow(ctx, `SELECT `+grantCols+` FROM oauth_grants WHERE id = ?`, id))
	return g, notFound(err, "authorization")
}

func insertGrant(ctx context.Context, q *store.Q, g *Grant) error {
	_, err := q.Exec(ctx, `INSERT INTO oauth_grants (`+grantCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.ClientID, g.UserID, g.AgentID, g.Scope, g.Resource, g.RedirectURI, ts(g.CreatedAt),
		tsPtr(g.LastUsedAt), tsPtr(g.KeyIssuedAt), tsPtr(g.RevokedAt))
	return err
}

func listAgentGrants(ctx context.Context, q *store.Q, agentID string) ([]*Grant, error) {
	rows, err := q.Query(ctx, `SELECT `+grantCols+` FROM oauth_grants WHERE agent_id = ? ORDER BY created_at DESC, id DESC`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// revokeGrant revokes a grant and every token issued under it.
func revokeGrant(ctx context.Context, q *store.Q, id string, now time.Time) error {
	if _, err := q.Exec(ctx, `UPDATE oauth_grants SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, ts(now), id); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE grant_id = ? AND revoked_at IS NULL`, ts(now), id)
	return err
}

// Code is a stored authorization code.
type Code struct {
	Hash          string
	GrantID       string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Resource      string
	Scope         string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	UsedAt        *time.Time
	FamilyID      string
}

func insertCode(ctx context.Context, q *store.Q, c *Code) error {
	_, err := q.Exec(ctx, `INSERT INTO oauth_codes (code_hash, grant_id, client_id, redirect_uri, code_challenge, resource, scope,
		created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Hash, c.GrantID, c.ClientID, c.RedirectURI, c.CodeChallenge, c.Resource, c.Scope, ts(c.CreatedAt), ts(c.ExpiresAt))
	return err
}

func getCode(ctx context.Context, q *store.Q, hash string) (*Code, error) {
	var (
		c                Code
		created, expires string
		used, family     sql.NullString
	)
	err := q.QueryRow(ctx, `SELECT code_hash, grant_id, client_id, redirect_uri, code_challenge, resource, scope, created_at,
		expires_at, used_at, family_id FROM oauth_codes WHERE code_hash = ?`, hash).
		Scan(&c.Hash, &c.GrantID, &c.ClientID, &c.RedirectURI, &c.CodeChallenge, &c.Resource, &c.Scope, &created, &expires, &used, &family)
	if err != nil {
		return nil, notFound(err, "code")
	}
	c.CreatedAt, c.ExpiresAt, c.UsedAt, c.FamilyID = parseTS(created), parseTS(expires), parseNull(used), family.String
	return &c, nil
}

// redeemCode marks a code used; false when it was used concurrently.
func redeemCode(ctx context.Context, q *store.Q, hash, family string, now time.Time) (bool, error) {
	res, err := q.Exec(ctx, `UPDATE oauth_codes SET used_at = ?, family_id = ? WHERE code_hash = ? AND used_at IS NULL`, ts(now), family, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Token kinds.
const (
	KindAccess  = "access"
	KindRefresh = "refresh"
)

// Token is a stored access or refresh token.
type Token struct {
	ID        string
	Hash      string
	Kind      string
	GrantID   string
	FamilyID  string
	ClientID  string
	Resource  string
	Scope     string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	RevokedAt *time.Time
}

const tokenCols = `id, token_hash, kind, grant_id, family_id, client_id, resource, scope, created_at, expires_at, used_at, revoked_at`

func insertToken(ctx context.Context, q *store.Q, t *Token) error {
	_, err := q.Exec(ctx, `INSERT INTO oauth_tokens (`+tokenCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Hash, t.Kind, t.GrantID, t.FamilyID, t.ClientID, t.Resource, t.Scope, ts(t.CreatedAt), ts(t.ExpiresAt),
		tsPtr(t.UsedAt), tsPtr(t.RevokedAt))
	return err
}

func getToken(ctx context.Context, q *store.Q, hash string) (*Token, error) {
	var (
		t                Token
		created, expires string
		used, revoked    sql.NullString
	)
	err := q.QueryRow(ctx, `SELECT `+tokenCols+` FROM oauth_tokens WHERE token_hash = ?`, hash).
		Scan(&t.ID, &t.Hash, &t.Kind, &t.GrantID, &t.FamilyID, &t.ClientID, &t.Resource, &t.Scope, &created, &expires, &used, &revoked)
	if err != nil {
		return nil, notFound(err, "token")
	}
	t.CreatedAt, t.ExpiresAt, t.UsedAt, t.RevokedAt = parseTS(created), parseTS(expires), parseNull(used), parseNull(revoked)
	return &t, nil
}

// useRefresh marks a refresh token rotated; false when it already was.
func useRefresh(ctx context.Context, q *store.Q, id string, now time.Time) (bool, error) {
	res, err := q.Exec(ctx, `UPDATE oauth_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL`, ts(now), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// revokeFamily revokes every token of a refresh chain; it returns how many
// were still active.
func revokeFamily(ctx context.Context, q *store.Q, family string, now time.Time) (int64, error) {
	if family == "" {
		return 0, nil
	}
	res, err := q.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE family_id = ? AND revoked_at IS NULL`, ts(now), family)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func revokeToken(ctx context.Context, q *store.Q, id string, now time.Time) error {
	_, err := q.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, ts(now), id)
	return err
}

func countActiveTokens(ctx context.Context, q *store.Q, grantID string, now time.Time) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM oauth_tokens WHERE grant_id = ? AND revoked_at IS NULL AND used_at IS NULL
		AND expires_at > ?`, grantID, ts(now)).Scan(&n)
	return n, err
}

// purge deletes expired codes and tokens (kept a day past expiry so replays
// are still recognised as such) and dynamically registered clients that
// were never used for 30 days.
func purge(ctx context.Context, q *store.Q, now time.Time) (int64, error) {
	var total int64
	for _, stmt := range []struct {
		sql string
		arg time.Time
	}{
		{`DELETE FROM oauth_codes WHERE expires_at < ?`, now.Add(-24 * time.Hour)},
		{`DELETE FROM oauth_tokens WHERE expires_at < ?`, now.Add(-24 * time.Hour)},
		{`DELETE FROM oauth_clients WHERE kind <> 'builtin' AND created_at < ?
			AND NOT EXISTS (SELECT 1 FROM oauth_grants g WHERE g.client_id = oauth_clients.id)`, now.Add(-30 * 24 * time.Hour)},
	} {
		res, err := q.Exec(ctx, stmt.sql, ts(stmt.arg))
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
