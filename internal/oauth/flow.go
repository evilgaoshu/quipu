package oauth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// AuthParams are the authorization request parameters carried from the
// GET /oauth/authorize request to the consent form and back.
var AuthParams = []string{"response_type", "client_id", "redirect_uri", "state", "code_challenge",
	"code_challenge_method", "scope", "resource", AgentNameParam}

// AgentNameParam is a Quipu extension of the authorization request: the
// built-in client (quipu login) suggests the new agent's name with it.
const AgentNameParam = "quipu_agent"

// AuthRequest is a validated authorization request.
type AuthRequest struct {
	Values      url.Values // the original parameters (AuthParams only)
	Client      *Client
	RedirectURI string
	State       string
	Challenge   string
	Resource    string // canonical
	Perms       domain.Perm
	AgentKey    bool
	Issuer      string
	// AgentName is the suggested name of a new agent.
	AgentName string
}

// AuthError is a failed authorization request. When Redirect is false the
// client or redirect URI could not be trusted, so the error is shown to the
// user instead of being sent back to the client.
type AuthError struct {
	*Error
	Redirect bool
	req      *AuthRequest
}

// RedirectURL is where to send the user agent for a redirectable error.
func (e *AuthError) RedirectURL() string {
	q := url.Values{"error": {e.Code}}
	if e.Description != "" {
		q.Set("error_description", e.Description)
	}
	return withQuery(e.req.RedirectURI, q, e.req.State, e.req.Issuer)
}

func withQuery(base string, q url.Values, state, iss string) string {
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", iss)
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	existing := u.Query()
	for k, v := range q {
		existing[k] = v
	}
	u.RawQuery = existing.Encode()
	return u.String()
}

// ParseAuthRequest validates an authorization request (RFC 6749 §4.1.1,
// OAuth 2.1, RFC 7636, RFC 8707).
func (s *Service) ParseAuthRequest(ctx context.Context, r *http.Request, v url.Values) (*AuthRequest, *AuthError) {
	for _, k := range AuthParams {
		if len(v[k]) > 1 {
			return nil, &AuthError{Error: oerr(400, "invalid_request", "parameter %s is repeated", k)}
		}
	}
	req := &AuthRequest{Values: url.Values{}, Issuer: s.Issuer(r), State: v.Get("state")}
	for _, k := range AuthParams {
		if val := v.Get(k); val != "" {
			req.Values.Set(k, val)
		}
	}
	c, e := s.LookupClient(ctx, v.Get("client_id"))
	if e != nil {
		return nil, &AuthError{Error: e}
	}
	req.Client = c
	ru := v.Get("redirect_uri")
	if ru == "" {
		if len(c.RedirectURIs) != 1 || c.Kind == KindBuiltin {
			return nil, &AuthError{Error: oerr(400, "invalid_request", "redirect_uri is required")}
		}
		ru = c.RedirectURIs[0]
	}
	if !MatchRedirectURI(c.RedirectURIs, ru) {
		return nil, &AuthError{Error: oerr(400, "invalid_request", "redirect_uri does not match any URI registered for this client")}
	}
	req.RedirectURI = ru
	fail := func(code, format string, args ...any) *AuthError {
		return &AuthError{Error: oerr(400, code, format, args...), Redirect: true, req: req}
	}
	if v.Get("response_type") != "code" {
		return nil, fail("unsupported_response_type", "response_type must be code")
	}
	req.Challenge = v.Get("code_challenge")
	if req.Challenge == "" {
		return nil, fail("invalid_request", "PKCE is required: send code_challenge with code_challenge_method=S256")
	}
	if v.Get("code_challenge_method") != "S256" {
		return nil, fail("invalid_request", "code_challenge_method must be S256")
	}
	if !validChallenge(req.Challenge) {
		return nil, fail("invalid_request", "code_challenge is not a base64url SHA-256 value")
	}
	want := s.Resource(r)
	if res := v.Get("resource"); res == "" {
		req.Resource = want
	} else if canon, err := CanonicalURL(res); err != nil || canon != want {
		return nil, fail("invalid_target", "resource must be %s", want)
	} else {
		req.Resource = canon
	}
	if sc, ok := v["scope"]; ok && strings.TrimSpace(sc[0]) != "" {
		req.Perms, req.AgentKey = ParseScope(sc[0])
	} else {
		req.Perms = DefaultScope
	}
	if c.ID != BuiltinCLIClient {
		req.AgentKey = false
	} else {
		req.AgentName = cleanText(v.Get(AgentNameParam), 100)
	}
	return req, nil
}

// Decision is the user's answer on the consent page.
type Decision struct {
	User *domain.Principal
	// Projects receive Perms on the agent (an existing agent keeps
	// whatever it had and gains Perms).
	Projects []string
	Perms    domain.Perm
	// AgentID binds the client to an existing agent; otherwise a new agent
	// named NewAgentName is created.
	AgentID      string
	NewAgentName string
	AgentKey     bool
}

// Deny records a refusal and returns the redirect to the client.
func (s *Service) Deny(ctx context.Context, req *AuthRequest, user *domain.Principal) string {
	_ = audit(ctx, s.st.Q, user.Actor(), "oauth.deny", "oauth_client", req.Client.ID,
		map[string]any{"client_name": req.Client.Name, "redirect_host": hostOf(req.RedirectURI)})
	return withQuery(req.RedirectURI, url.Values{"error": {"access_denied"}, "error_description": {"the user denied the request"}}, req.State, req.Issuer)
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

// Approve applies the user's decision: it creates or picks the agent, adds
// grants on the chosen projects, records the consent and issues an
// authorization code. It returns the redirect to the client.
func (s *Service) Approve(ctx context.Context, req *AuthRequest, d Decision) (string, error) {
	if !d.User.IsUser() {
		return "", domain.Forbiddenf("only a signed-in user can authorize clients")
	}
	if d.Perms&^domain.PermValid != 0 {
		return "", domain.Invalidf("unknown permissions")
	}
	agentKey := d.AgentKey && req.AgentKey
	// Check the projects before creating anything.
	for _, pid := range d.Projects {
		if _, err := s.svc.Projects.Get(ctx, d.User, pid); err != nil {
			return "", err
		}
	}
	var ag *domain.Agent
	var err error
	if d.AgentID != "" {
		if ag, err = s.svc.Agents.Owned(ctx, d.User, d.AgentID); err != nil {
			return "", err
		}
		if ag.DisabledAt != nil {
			return "", domain.Invalidf("agent %q is disabled", ag.Name)
		}
	} else {
		name := strings.TrimSpace(d.NewAgentName)
		if name == "" {
			name = req.Client.DisplayName()
		}
		ag, err = s.svc.Agents.Create(ctx, d.User, service.CreateAgentInput{
			Name: name, Harness: harnessOf(req.Client), Description: "authorized via OAuth by " + req.Client.DisplayName(),
		})
		if errors.Is(err, domain.ErrConflict) {
			return "", domain.Conflictf("an agent named %q already exists; choose another name or bind to it", name)
		}
		if err != nil {
			return "", err
		}
	}
	if len(d.Projects) > 0 && d.Perms != domain.PermNone {
		existing := map[string]domain.Perm{}
		if d.AgentID != "" {
			gs, err := s.svc.Grants.List(ctx, d.User, ag.ID)
			if err != nil {
				return "", err
			}
			for _, g := range gs {
				existing[g.ProjectID] = g.Perms
			}
		}
		for _, pid := range d.Projects {
			if _, err := s.svc.Grants.Put(ctx, d.User, ag.ID, pid, existing[pid]|d.Perms); err != nil {
				return "", err
			}
		}
	}
	code, err := randomToken(CodePrefix)
	if err != nil {
		return "", err
	}
	now := s.now()
	g := &Grant{ID: domain.NewID(), ClientID: req.Client.ID, UserID: d.User.UserID, AgentID: ag.ID,
		Scope: FormatScope(d.Perms, agentKey), Resource: req.Resource, RedirectURI: req.RedirectURI, CreatedAt: now}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := insertGrant(ctx, q, g); err != nil {
			return err
		}
		if err := insertCode(ctx, q, &Code{Hash: hashToken(code), GrantID: g.ID, ClientID: req.Client.ID, RedirectURI: req.RedirectURI,
			CodeChallenge: req.Challenge, Resource: req.Resource, Scope: g.Scope, CreatedAt: now, ExpiresAt: now.Add(CodeTTL)}); err != nil {
			return err
		}
		return audit(ctx, q, d.User.Actor(), "oauth.authorize", "agent", ag.ID, map[string]any{
			"grant_id": g.ID, "client_id": req.Client.ID, "client_name": req.Client.Name, "scope": g.Scope,
			"projects": d.Projects, "new_agent": d.AgentID == "", "redirect_host": hostOf(req.RedirectURI),
		})
	})
	if err != nil {
		return "", err
	}
	return withQuery(req.RedirectURI, url.Values{"code": {code}}, req.State, req.Issuer), nil
}

// harnessOf guesses the harness from a client's name for the agent record.
func harnessOf(c *Client) string {
	n := strings.ToLower(c.Name + " " + c.SoftwareID)
	switch {
	case c.ID == BuiltinCLIClient:
		return ""
	case strings.Contains(n, "claude"):
		return "claude-code"
	case strings.Contains(n, "codex"):
		return "codex"
	case strings.Contains(n, "gemini"):
		return "gemini-cli"
	case strings.Contains(n, "cursor"):
		return "cursor"
	}
	return "mcp"
}

// ---- token endpoint ----

// TokenResponse is a successful token response (RFC 6749 §5.1).
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope"`
}

// Token handles POST /oauth/token.
func (s *Service) Token(ctx context.Context, r *http.Request, form url.Values) (*TokenResponse, *Error) {
	ip := clientIP(r)
	if ok, wait := s.tokLimiter.Allow(ip); !ok {
		return nil, oerr(429, "too_many_requests", "too many failed token requests; retry in %s", wait.Round(time.Second))
	}
	for _, k := range []string{"grant_type", "code", "redirect_uri", "code_verifier", "refresh_token", "resource", "client_id"} {
		if len(form[k]) > 1 {
			return nil, oerr(400, "invalid_request", "parameter %s is repeated", k)
		}
	}
	c, e := s.authenticateClient(ctx, r, form)
	if e != nil {
		s.tokLimiter.Take(ip)
		return nil, e
	}
	var resp *TokenResponse
	switch form.Get("grant_type") {
	case "authorization_code":
		resp, e = s.exchangeCode(ctx, r, c, form)
	case "refresh_token":
		resp, e = s.refresh(ctx, r, c, form)
	case "":
		e = oerr(400, "invalid_request", "grant_type is required")
	default:
		e = oerr(400, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
	if e != nil {
		s.tokLimiter.Take(ip)
	}
	return resp, e
}

func (s *Service) exchangeCode(ctx context.Context, r *http.Request, c *Client, form url.Values) (*TokenResponse, *Error) {
	code, verifier, redirect := form.Get("code"), form.Get("code_verifier"), form.Get("redirect_uri")
	if code == "" || verifier == "" {
		return nil, oerr(400, "invalid_request", "code and code_verifier are required")
	}
	now := s.now()
	var resp *TokenResponse
	var oe *Error
	err := s.st.InTx(ctx, func(q *store.Q) error {
		cd, err := getCode(ctx, q, hashToken(code))
		if errors.Is(err, domain.ErrNotFound) {
			oe = oerr(400, "invalid_grant", "unknown authorization code")
			return nil
		}
		if err != nil {
			return err
		}
		if cd.ClientID != c.ID {
			oe = oerr(400, "invalid_grant", "the code was issued to another client")
			return nil
		}
		if cd.UsedAt != nil {
			n, err := revokeFamily(ctx, q, cd.FamilyID, now)
			if err != nil {
				return err
			}
			oe = oerr(400, "invalid_grant", "the authorization code was already used; the tokens issued for it are revoked")
			g, _ := getGrant(ctx, q, cd.GrantID)
			actor := domain.Actor{Type: domain.ActorSystem}
			if g != nil {
				actor = domain.Actor{Type: domain.ActorAgent, ID: g.AgentID}
			}
			if err := audit(ctx, q, actor, "oauth.code_replay", "oauth_grant", cd.GrantID,
				map[string]any{"client_id": c.ID, "revoked_tokens": n}); err != nil {
				return err
			}
			return nil // commit the revocation, then report the error
		}
		if !now.Before(cd.ExpiresAt) {
			oe = oerr(400, "invalid_grant", "the authorization code has expired")
			return nil
		}
		if redirect != cd.RedirectURI {
			oe = oerr(400, "invalid_grant", "redirect_uri does not match the authorization request")
			return nil
		}
		if !validVerifier(verifier) || !equalConst(s256(verifier), cd.CodeChallenge) {
			oe = oerr(400, "invalid_grant", "PKCE verification failed (code_verifier does not match code_challenge)")
			return nil
		}
		if res := form.Get("resource"); res != "" {
			if canon, err := CanonicalURL(res); err != nil || canon != cd.Resource {
				oe = oerr(400, "invalid_target", "resource must be %s", cd.Resource)
				return nil
			}
		}
		g, err := getGrant(ctx, q, cd.GrantID)
		if err != nil {
			return err
		}
		if e := s.grantUsable(ctx, q, g); e != nil {
			oe = e
			return nil
		}
		family := domain.NewID()
		ok, err := redeemCode(ctx, q, cd.Hash, family, now)
		if err != nil {
			return err
		}
		if !ok {
			oe = oerr(400, "invalid_grant", "the authorization code was already used")
			return nil
		}
		resp, err = s.issue(ctx, q, g, family, c.ID, cd.Resource, cd.Scope, now)
		if err != nil {
			return err
		}
		return audit(ctx, q, domain.Actor{Type: domain.ActorAgent, ID: g.AgentID}, "oauth.token_issue", "oauth_grant", g.ID,
			map[string]any{"client_id": c.ID, "scope": cd.Scope, "grant_type": "authorization_code"})
	})
	if err != nil {
		s.log.Error("token: exchange code", "err", err)
		return nil, oerr(500, "server_error", "internal error")
	}
	if oe != nil {
		return nil, oe
	}
	return resp, nil
}

func (s *Service) refresh(ctx context.Context, r *http.Request, c *Client, form url.Values) (*TokenResponse, *Error) {
	raw := form.Get("refresh_token")
	if raw == "" {
		return nil, oerr(400, "invalid_request", "refresh_token is required")
	}
	if !strings.HasPrefix(raw, RefreshTokenPrefix) {
		return nil, oerr(400, "invalid_grant", "invalid refresh token")
	}
	now := s.now()
	var resp *TokenResponse
	var oe *Error
	err := s.st.InTx(ctx, func(q *store.Q) error {
		t, err := getToken(ctx, q, hashToken(raw))
		if errors.Is(err, domain.ErrNotFound) {
			oe = oerr(400, "invalid_grant", "invalid refresh token")
			return nil
		}
		if err != nil {
			return err
		}
		if t.Kind != KindRefresh || t.ClientID != c.ID {
			oe = oerr(400, "invalid_grant", "invalid refresh token")
			return nil
		}
		if t.RevokedAt != nil {
			oe = oerr(400, "invalid_grant", "the refresh token has been revoked")
			return nil
		}
		g, err := getGrant(ctx, q, t.GrantID)
		if err != nil {
			return err
		}
		replay := func() error {
			n, err := revokeFamily(ctx, q, t.FamilyID, now)
			if err != nil {
				return err
			}
			oe = oerr(400, "invalid_grant", "refresh token reuse detected; this authorization's tokens are revoked, sign in again")
			if err := audit(ctx, q, domain.Actor{Type: domain.ActorAgent, ID: g.AgentID}, "oauth.refresh_replay", "oauth_grant", g.ID,
				map[string]any{"client_id": c.ID, "family_id": t.FamilyID, "revoked_tokens": n}); err != nil {
				return err
			}
			return nil // commit the revocation, then report the error
		}
		if t.UsedAt != nil {
			return replay()
		}
		if !now.Before(t.ExpiresAt) {
			oe = oerr(400, "invalid_grant", "the refresh token has expired")
			return nil
		}
		if res := form.Get("resource"); res != "" {
			if canon, err := CanonicalURL(res); err != nil || canon != t.Resource {
				oe = oerr(400, "invalid_target", "resource must be %s", t.Resource)
				return nil
			}
		}
		scope := t.Scope
		if sc := strings.TrimSpace(form.Get("scope")); sc != "" {
			have, haveKey := ParseScope(t.Scope)
			want, wantKey := ParseScope(sc)
			if want&^have != 0 || (wantKey && !haveKey) {
				oe = oerr(400, "invalid_scope", "a refresh can only narrow the scope")
				return nil
			}
			scope = FormatScope(want, wantKey)
		}
		if e := s.grantUsable(ctx, q, g); e != nil {
			oe = e
			return nil
		}
		ok, err := useRefresh(ctx, q, t.ID, now)
		if err != nil {
			return err
		}
		if !ok {
			return replay()
		}
		resp, err = s.issue(ctx, q, g, t.FamilyID, c.ID, t.Resource, scope, now)
		if err != nil {
			return err
		}
		return audit(ctx, q, domain.Actor{Type: domain.ActorAgent, ID: g.AgentID}, "oauth.token_refresh", "oauth_grant", g.ID,
			map[string]any{"client_id": c.ID, "scope": scope})
	})
	if err != nil {
		s.log.Error("token: refresh", "err", err)
		return nil, oerr(500, "server_error", "internal error")
	}
	if oe != nil {
		return nil, oe
	}
	return resp, nil
}

// grantUsable checks that the consent is still valid and its agent and
// user are enabled.
func (s *Service) grantUsable(ctx context.Context, q *store.Q, g *Grant) *Error {
	if g.RevokedAt != nil {
		return oerr(400, "invalid_grant", "the authorization has been revoked")
	}
	ag, err := q.GetAgent(ctx, g.AgentID)
	if err != nil {
		return oerr(400, "invalid_grant", "the agent no longer exists")
	}
	u, err := q.GetUser(ctx, g.UserID)
	if err != nil {
		return oerr(400, "invalid_grant", "the user no longer exists")
	}
	if ag.DisabledAt != nil || u.DisabledAt != nil {
		return oerr(400, "invalid_grant", "the agent or its user is disabled")
	}
	return nil
}

// issue creates an access token and a refresh token in a family.
func (s *Service) issue(ctx context.Context, q *store.Q, g *Grant, family, clientID, resource, scope string, now time.Time) (*TokenResponse, error) {
	access, err := randomToken(AccessTokenPrefix)
	if err != nil {
		return nil, err
	}
	refresh, err := randomToken(RefreshTokenPrefix)
	if err != nil {
		return nil, err
	}
	attl, rttl := s.cfg.OAuth.AccessTokenTTL.D(), s.cfg.OAuth.RefreshTokenTTL.D()
	for _, t := range []*Token{
		{ID: domain.NewID(), Hash: hashToken(access), Kind: KindAccess, ExpiresAt: now.Add(attl)},
		{ID: domain.NewID(), Hash: hashToken(refresh), Kind: KindRefresh, ExpiresAt: now.Add(rttl)},
	} {
		t.GrantID, t.FamilyID, t.ClientID, t.Resource, t.Scope, t.CreatedAt = g.ID, family, clientID, resource, scope, now
		if err := insertToken(ctx, q, t); err != nil {
			return nil, err
		}
	}
	return &TokenResponse{AccessToken: access, TokenType: "Bearer", ExpiresIn: int64(attl.Seconds()), RefreshToken: refresh, Scope: scope}, nil
}

// ---- resource server side ----

// AuthenticateAccess resolves an access token presented to the resource
// whose canonical URI is resource. Every failure is ErrUnauthenticated.
func (s *Service) AuthenticateAccess(ctx context.Context, token, resource string) (*domain.Principal, error) {
	if !s.Enabled() {
		return nil, domain.Unauthenticatedf("OAuth is disabled on this server")
	}
	if !strings.HasPrefix(token, AccessTokenPrefix) || len(token) > 128 {
		return nil, domain.Unauthenticatedf("malformed access token")
	}
	t, err := getToken(ctx, s.st.Q, hashToken(token))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.Unauthenticatedf("invalid access token")
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	switch {
	case t.Kind != KindAccess:
		return nil, domain.Unauthenticatedf("invalid access token")
	case t.RevokedAt != nil:
		return nil, domain.Unauthenticatedf("access token has been revoked")
	case !now.Before(t.ExpiresAt):
		return nil, domain.Unauthenticatedf("access token has expired")
	case t.Resource != resource:
		return nil, domain.Unauthenticatedf("access token was issued for %s, not for this resource", t.Resource)
	}
	g, err := getGrant(ctx, s.st.Q, t.GrantID)
	if err != nil {
		return nil, domain.Unauthenticatedf("invalid access token")
	}
	if g.RevokedAt != nil {
		return nil, domain.Unauthenticatedf("the authorization has been revoked")
	}
	ag, err := s.st.GetAgent(ctx, g.AgentID)
	if err != nil {
		return nil, domain.Unauthenticatedf("invalid access token")
	}
	u, err := s.st.GetUser(ctx, g.UserID)
	if err != nil {
		return nil, domain.Unauthenticatedf("invalid access token")
	}
	if ag.DisabledAt != nil {
		return nil, domain.Unauthenticatedf("agent is disabled")
	}
	if u.DisabledAt != nil {
		return nil, domain.Unauthenticatedf("user is disabled")
	}
	if g.LastUsedAt == nil || now.Sub(*g.LastUsedAt) >= touchInterval {
		if _, err := s.st.Exec(ctx, `UPDATE oauth_grants SET last_used_at = ? WHERE id = ?`, ts(now), g.ID); err != nil {
			s.log.Warn("record oauth grant use", "err", err)
		}
	}
	perms, _ := ParseScope(t.Scope)
	return &domain.Principal{
		Type: domain.ActorAgent, UserID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin,
		AgentID: ag.ID, AgentName: ag.Name, OAuthGrantID: g.ID, OAuthScope: perms,
	}, nil
}

// ---- revocation (RFC 7009) ----

// Revoke revokes a refresh token (with its whole chain), an access token,
// or an agent API key (qp_...). Unknown tokens are not an error.
func (s *Service) Revoke(ctx context.Context, r *http.Request, form url.Values) *Error {
	token := strings.TrimSpace(form.Get("token"))
	if token == "" {
		return oerr(400, "invalid_request", "token is required")
	}
	if strings.HasPrefix(token, service.KeyPrefix) {
		if err := s.svc.Agents.RevokeByPlaintext(ctx, token); err != nil {
			s.log.Error("revoke api key", "err", err)
			return oerr(500, "server_error", "internal error")
		}
		return nil
	}
	c, e := s.authenticateClient(ctx, r, form)
	if e != nil {
		return e
	}
	now := s.now()
	err := s.st.InTx(ctx, func(q *store.Q) error {
		t, err := getToken(ctx, q, hashToken(token))
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if t.ClientID != c.ID || t.RevokedAt != nil {
			return nil // RFC 7009 §2.1: not this client's token; say nothing
		}
		var n int64
		if t.Kind == KindRefresh {
			if n, err = revokeFamily(ctx, q, t.FamilyID, now); err != nil {
				return err
			}
		} else if err := revokeToken(ctx, q, t.ID, now); err != nil {
			return err
		} else {
			n = 1
		}
		g, _ := getGrant(ctx, q, t.GrantID)
		actor := domain.Actor{Type: domain.ActorSystem}
		if g != nil {
			actor = domain.Actor{Type: domain.ActorAgent, ID: g.AgentID}
		}
		return audit(ctx, q, actor, "oauth.token_revoke", "oauth_grant", t.GrantID,
			map[string]any{"client_id": c.ID, "kind": t.Kind, "revoked_tokens": n})
	})
	if err != nil {
		s.log.Error("revoke token", "err", err)
		return oerr(500, "server_error", "internal error")
	}
	return nil
}

// ---- agent key for `quipu login` ----

// AgentKey is the response of POST /oauth/agent-key.
type AgentKey struct {
	APIKey    string    `json:"api_key"`
	KeyID     string    `json:"key_id"`
	AgentID   string    `json:"agent_id"`
	AgentName string    `json:"agent_name"`
	UserID    string    `json:"user_id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

// IssueAgentKey turns an OAuth token with the agent_key scope into a
// long-lived API key of the same agent, once per authorization. It is how
// `quipu login` gets the key the hook client needs.
func (s *Service) IssueAgentKey(ctx context.Context, p *domain.Principal, name string) (*AgentKey, error) {
	if p == nil || p.OAuthGrantID == "" {
		return nil, domain.Forbiddenf("this endpoint needs an OAuth access token")
	}
	g, err := getGrant(ctx, s.st.Q, p.OAuthGrantID)
	if err != nil {
		return nil, domain.Unauthenticatedf("invalid access token")
	}
	if _, ok := ParseScope(g.Scope); !ok || g.ClientID != BuiltinCLIClient {
		return nil, domain.Forbiddenf("the authorization does not include the %s scope", ScopeAgentKey)
	}
	now := s.now()
	res, err := s.st.Exec(ctx, `UPDATE oauth_grants SET key_issued_at = ? WHERE id = ? AND key_issued_at IS NULL AND revoked_at IS NULL`, ts(now), g.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, domain.Forbiddenf("an API key was already issued for this authorization; run `quipu login` again")
	}
	u, err := s.svc.Users.Get(ctx, g.UserID)
	if err != nil {
		return nil, err
	}
	owner := service.PrincipalFor(u)
	name = cleanText(name, 100)
	if name == "" {
		name = "quipu login"
	}
	k, plaintext, err := s.svc.Agents.CreateKey(ctx, owner, g.AgentID, service.CreateKeyInput{Name: name})
	if err != nil {
		return nil, err
	}
	ag, err := s.svc.Agents.Get(ctx, owner, g.AgentID)
	if err != nil {
		return nil, err
	}
	_ = audit(ctx, s.st.Q, domain.Actor{Type: domain.ActorAgent, ID: g.AgentID}, "oauth.agent_key", "api_key", k.ID,
		map[string]any{"grant_id": g.ID, "prefix": k.Prefix})
	return &AgentKey{APIKey: plaintext, KeyID: k.ID, AgentID: ag.ID, AgentName: ag.Name, UserID: u.ID, Username: u.Username, CreatedAt: k.CreatedAt}, nil
}

// ---- grant management (REST) ----

// GrantView is an OAuth authorization of an agent, as listed by
// GET /v1/agents/{id}/oauth-grants.
type GrantView struct {
	ID           string     `json:"id"`
	AgentID      string     `json:"agent_id"`
	ClientID     string     `json:"client_id"`
	ClientName   string     `json:"client_name"`
	ClientKind   string     `json:"client_kind"`
	ClientURI    string     `json:"client_uri,omitempty"`
	RedirectURI  string     `json:"redirect_uri"`
	Scope        []string   `json:"scope"`
	Resource     string     `json:"resource"`
	ActiveTokens int        `json:"active_tokens"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	KeyIssuedAt  *time.Time `json:"key_issued_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
}

// ListGrants lists an agent's OAuth authorizations (its owner only).
func (s *Service) ListGrants(ctx context.Context, p *domain.Principal, agentID string) ([]GrantView, error) {
	if _, err := s.svc.Agents.Owned(ctx, p, agentID); err != nil {
		return nil, err
	}
	gs, err := listAgentGrants(ctx, s.st.Q, agentID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]GrantView, 0, len(gs))
	clients := map[string]*Client{}
	for _, g := range gs {
		c, ok := clients[g.ClientID]
		if !ok {
			c, _ = getClient(ctx, s.st.Q, g.ClientID)
			clients[g.ClientID] = c
		}
		v := GrantView{ID: g.ID, AgentID: g.AgentID, ClientID: g.ClientID, RedirectURI: g.RedirectURI,
			Scope: strings.Fields(g.Scope), Resource: g.Resource, CreatedAt: g.CreatedAt, LastUsedAt: g.LastUsedAt,
			KeyIssuedAt: g.KeyIssuedAt, RevokedAt: g.RevokedAt}
		if v.Scope == nil {
			v.Scope = []string{}
		}
		if c != nil {
			v.ClientName, v.ClientKind, v.ClientURI = c.Name, c.Kind, c.ClientURI
		}
		if g.RevokedAt == nil {
			if v.ActiveTokens, err = countActiveTokens(ctx, s.st.Q, g.ID, now); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// RevokeGrant revokes an authorization and all its tokens (its owner only).
// API keys issued through it (quipu login) are separate and stay valid.
func (s *Service) RevokeGrant(ctx context.Context, p *domain.Principal, agentID, grantID string) error {
	if _, err := s.svc.Agents.Owned(ctx, p, agentID); err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		g, err := getGrant(ctx, q, grantID)
		if err != nil {
			return err
		}
		if g.AgentID != agentID {
			return domain.NotFoundf("authorization not found")
		}
		if err := revokeGrant(ctx, q, g.ID, s.now()); err != nil {
			return err
		}
		return audit(ctx, q, p.Actor(), "oauth.grant_revoke", "agent", agentID,
			map[string]any{"grant_id": g.ID, "client_id": g.ClientID})
	})
}

// Purge deletes expired codes and tokens and stale dynamic clients.
func (s *Service) Purge(ctx context.Context) (int64, error) {
	return purge(ctx, s.st.Q, s.now())
}

// Scopes lists the scopes the server supports.
func Scopes(includeAgentKey bool) []string {
	out := slices.Clone(PermScopes)
	if includeAgentKey {
		out = append(out, ScopeAgentKey)
	}
	return out
}
