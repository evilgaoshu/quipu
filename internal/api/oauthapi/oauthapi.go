// Package oauthapi serves the OAuth 2.1 authorization server for MCP
// clients (internal/oauth) and the REST endpoints that list and revoke an
// agent's OAuth authorizations:
//
//	GET    /.well-known/oauth-protected-resource[/mcp]  RFC 9728 metadata of /mcp
//	GET    /.well-known/oauth-authorization-server      RFC 8414 metadata
//	POST   /oauth/register                              dynamic client registration (RFC 7591)
//	GET    /oauth/authorize                             sign-in (if needed, with the second factor) and consent page
//	POST   /oauth/authorize                             the consent decision
//	POST   /oauth/token                                 authorization_code and refresh_token grants
//	POST   /oauth/revoke                                token revocation (RFC 7009)
//	POST   /oauth/agent-key                             API key for `quipu login` (agent_key scope)
//	GET    /v1/agents/{id}/oauth-grants                 an agent's authorizations
//	DELETE /v1/agents/{id}/oauth-grants/{grant_id}      revoke one
//
// The sign-in and consent pages are server-rendered HTML (no scripts,
// Content-Security-Policy with frame-ancestors 'none'). OAuth access tokens
// are accepted only by /mcp (their audience) and /oauth/agent-key; /v1
// keeps using API keys and the Web session.
package oauthapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	authapi "github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/clientip"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/oauth"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() {
	api.RegisterModule("oauth", Register)
	api.RegisterBearerPrefix(oauth.AccessTokenPrefix, accessTokenAuth)
	api.RegisterBearerPrefix(oauth.RefreshTokenPrefix, func(*http.Request, *app.App, string) (*domain.Principal, error) {
		return nil, domain.Unauthenticatedf("a refresh token cannot be used as an access token")
	})
}

// AgentKeyPath is the endpoint `quipu login` calls with its access token.
const AgentKeyPath = "/oauth/agent-key"

// accessTokenAuth authenticates an OAuth access token. Tokens are bound to
// the MCP endpoint (RFC 8707 audience), so they are refused elsewhere,
// except by the agent-key endpoint of the same server.
func accessTokenAuth(r *http.Request, a *app.App, token string) (*domain.Principal, error) {
	if r.URL.Path != oauth.MCPPath && r.URL.Path != AgentKeyPath {
		return nil, domain.Unauthenticatedf("OAuth access tokens are only valid for the MCP endpoint %s; use an API key here", oauth.MCPPath)
	}
	return a.OAuth.AuthenticateAccess(r.Context(), token, a.OAuth.Resource(r))
}

// GrantsResponse is the body of GET /v1/agents/{id}/oauth-grants.
type GrantsResponse struct {
	Items []oauth.GrantView `json:"items"`
}

// AgentKeyRequest is the optional body of POST /oauth/agent-key.
type AgentKeyRequest struct {
	// Name labels the new key (default "quipu login").
	Name string `json:"name,omitempty"`
}

// Login rate limits, as for POST /v1/auth/login.
var (
	ipBurst, ipEvery     = 20, 6 * time.Second
	userBurst, userEvery = 10, 30 * time.Second
)

const (
	csrfCookie   = "quipu_oauth_csrf"
	maxFormBytes = 64 << 10
)

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	on := func(h api.HandlerFunc) api.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) error {
			if !a.OAuth.Enabled() {
				return api.Errorf(http.StatusNotFound, api.CodeNotFound, "OAuth is disabled on this server (oauth.enabled)")
			}
			return h(w, req)
		}
	}
	byIP := oauth.NewLimiter(ipBurst, ipEvery)
	byUser := oauth.NewLimiter(userBurst, userEvery)

	prm := on(func(w http.ResponseWriter, req *http.Request) error {
		w.Header().Set("Cache-Control", "public, max-age=300")
		api.WriteJSON(w, http.StatusOK, a.OAuth.ResourceMetadata(req))
		return nil
	})
	r.Handle("GET /.well-known/oauth-protected-resource", prm, api.Public())
	r.Handle("GET /.well-known/oauth-protected-resource/mcp", prm, api.Public())
	r.Handle("GET /.well-known/oauth-authorization-server", on(func(w http.ResponseWriter, req *http.Request) error {
		w.Header().Set("Cache-Control", "public, max-age=300")
		api.WriteJSON(w, http.StatusOK, a.OAuth.ServerMetadata(req))
		return nil
	}), api.Public())

	r.Handle("POST /oauth/register", on(func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			writeOAuthError(w, &oauth.Error{Status: http.StatusForbidden, Code: "access_denied", Description: "dynamic client registration is disabled in demo mode"})
			return nil
		}
		var in oauth.RegistrationRequest
		if ct := req.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			writeOAuthError(w, &oauth.Error{Status: 400, Code: "invalid_client_metadata", Description: "Content-Type must be application/json"})
			return nil
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxFormBytes)).Decode(&in); err != nil {
			writeOAuthError(w, &oauth.Error{Status: 400, Code: "invalid_client_metadata", Description: "invalid JSON client metadata"})
			return nil
		}
		resp, e := a.OAuth.Register(req.Context(), req, in)
		if e != nil {
			writeOAuthError(w, e)
			return nil
		}
		noStore(w)
		api.WriteJSON(w, http.StatusCreated, resp)
		return nil
	}), api.Public())

	r.Handle("GET /oauth/authorize", on(func(w http.ResponseWriter, req *http.Request) error {
		ar, ae := a.OAuth.ParseAuthRequest(req.Context(), req, req.URL.Query())
		if ae != nil {
			authError(w, req, ae)
			return nil
		}
		user, sess := webSession(req, a)
		if user == nil {
			http.Redirect(w, req, "/oauth/login?return="+url.QueryEscape("/oauth/authorize?"+req.URL.RawQuery), http.StatusFound)
			return nil
		}
		if len(sess.RequiredActions) > 0 {
			renderAccountSetup(w, sess)
			return nil
		}
		renderConsent(w, req, a, ar, user, sess.CSRFToken, "", http.StatusOK)
		return nil
	}), api.Public())

	r.Handle("POST /oauth/authorize", on(func(w http.ResponseWriter, req *http.Request) error {
		req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
		if err := req.ParseForm(); err != nil {
			oauth.RenderMessage(w, http.StatusBadRequest, "Bad request", "The form could not be read.", "")
			return nil
		}
		user, sess := webSession(req, a)
		if user == nil {
			oauth.RenderMessage(w, http.StatusUnauthorized, "Signed out",
				"Your Quipu session ended before you answered. Start the connection again from your client.", "")
			return nil
		}
		if !sameOrigin(req) || !equal(req.PostForm.Get("csrf"), sess.CSRFToken) {
			oauth.RenderMessage(w, http.StatusForbidden, "Request refused",
				"The consent form did not come from this Quipu server (CSRF check failed). Start the connection again.", "")
			return nil
		}
		if len(sess.RequiredActions) > 0 {
			renderAccountSetup(w, sess)
			return nil
		}
		params := url.Values{}
		for _, k := range oauth.AuthParams {
			if vs, ok := req.PostForm[k]; ok {
				params[k] = vs
			}
		}
		ar, ae := a.OAuth.ParseAuthRequest(req.Context(), req, params)
		if ae != nil {
			authError(w, req, ae)
			return nil
		}
		if req.PostForm.Get("action") != "approve" {
			http.Redirect(w, req, a.OAuth.Deny(req.Context(), ar, user), http.StatusSeeOther)
			return nil
		}
		perms, _ := oauth.ParseScope(strings.Join(req.PostForm["perm"], " "))
		d := oauth.Decision{User: user, Projects: dedupe(req.PostForm["project"]), Perms: perms,
			AgentKey: !a.Config.Demo.Enabled && req.PostForm.Get("agent_key") == "1"}
		if req.PostForm.Get("agent_mode") == "existing" {
			d.AgentID = req.PostForm.Get("agent_id")
		} else {
			d.NewAgentName = req.PostForm.Get("agent_name")
		}
		to, err := a.OAuth.Approve(req.Context(), ar, d)
		if err != nil {
			var de *domain.Error
			if !errors.As(err, &de) {
				api.LoggerFrom(req.Context()).Error("oauth approve", "err", err)
				oauth.RenderMessage(w, http.StatusInternalServerError, "Something went wrong", "The authorization could not be saved.", "")
				return nil
			}
			renderConsent(w, req, a, ar, user, sess.CSRFToken, de.Msg, http.StatusBadRequest)
			return nil
		}
		http.Redirect(w, req, to, http.StatusSeeOther)
		return nil
	}), api.Public())

	r.Handle("GET /oauth/login", on(func(w http.ResponseWriter, req *http.Request) error {
		ret := oauth.SafeReturn(req.URL.Query().Get("return"))
		if ret == "" {
			oauth.RenderMessage(w, http.StatusBadRequest, "Nothing to sign in for",
				"This page is part of connecting an MCP client. Start from your client, or sign in to the Web UI.", "")
			return nil
		}
		if user, _ := webSession(req, a); user != nil {
			http.Redirect(w, req, ret, http.StatusFound)
			return nil
		}
		renderLogin(w, req, a, ret, "", "", http.StatusOK)
		return nil
	}), api.Public(), api.Internal())

	r.Handle("POST /oauth/login", on(func(w http.ResponseWriter, req *http.Request) error {
		req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
		if err := req.ParseForm(); err != nil {
			oauth.RenderMessage(w, http.StatusBadRequest, "Bad request", "The form could not be read.", "")
			return nil
		}
		ret := oauth.SafeReturn(req.PostForm.Get("return"))
		if ret == "" {
			oauth.RenderMessage(w, http.StatusBadRequest, "Bad request", "Missing or invalid return address.", "")
			return nil
		}
		c, err := req.Cookie(csrfCookie)
		if err != nil || !sameOrigin(req) || !equal(req.PostForm.Get("csrf"), c.Value) {
			renderLogin(w, req, a, ret, "", "The sign-in form expired. Please try again.", http.StatusForbidden)
			return nil
		}
		username := strings.TrimSpace(req.PostForm.Get("username"))
		ipKey, userKey := clientIP(req), strings.ToLower(username)
		limits := []struct {
			l   *oauth.Limiter
			key string
		}{{byIP, ipKey}, {byUser, userKey}}
		if authapi.SharedDemoAccount(a, userKey) {
			limits = limits[:1] // see POST /v1/auth/login
		}
		for _, chk := range limits {
			if ok, wait := chk.l.Allow(chk.key); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				renderLogin(w, req, a, ret, username, "Too many failed sign-ins; wait "+wait.Round(time.Second).String()+" and try again.", http.StatusTooManyRequests)
				return nil
			}
		}
		res, err := a.Sessions.Login(req.Context(), username, req.PostForm.Get("password"),
			service.LoginMeta{IP: ipKey, UserAgent: req.UserAgent()})
		if err != nil {
			if errors.Is(err, domain.ErrUnauthenticated) {
				byIP.Take(ipKey)
				if len(limits) > 1 {
					byUser.Take(userKey)
				}
				renderLogin(w, req, a, ret, username, "Invalid username or password.", http.StatusUnauthorized)
				return nil
			}
			return err
		}
		if res.Challenge != nil {
			renderSecondFactor(w, req, a, ret, res.Challenge.Token, "", http.StatusOK)
			return nil
		}
		finishLogin(w, req, a, res, ret)
		return nil
	}), api.Public(), api.Internal())

	// The second-factor step of the sign-in page (users with two-factor
	// authentication). The challenge token travels in a hidden field; codes
	// are rate limited per user by the service, shared with the Web login.
	r.Handle("POST /oauth/login/2fa", on(func(w http.ResponseWriter, req *http.Request) error {
		req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
		if err := req.ParseForm(); err != nil {
			oauth.RenderMessage(w, http.StatusBadRequest, "Bad request", "The form could not be read.", "")
			return nil
		}
		ret := oauth.SafeReturn(req.PostForm.Get("return"))
		if ret == "" {
			oauth.RenderMessage(w, http.StatusBadRequest, "Bad request", "Missing or invalid return address.", "")
			return nil
		}
		token := req.PostForm.Get("mfa_token")
		c, err := req.Cookie(csrfCookie)
		if err != nil || !sameOrigin(req) || !equal(req.PostForm.Get("csrf"), c.Value) {
			renderLogin(w, req, a, ret, "", "The sign-in form expired. Please try again.", http.StatusForbidden)
			return nil
		}
		res, err := a.Sessions.CompleteLogin(req.Context(), token, req.PostForm.Get("code"),
			service.LoginMeta{IP: clientIP(req), UserAgent: req.UserAgent()})
		switch {
		case errors.Is(err, service.ErrMFAChallengeExpired):
			renderLogin(w, req, a, ret, "", "The sign-in expired or had too many wrong codes. Please sign in again.", http.StatusUnauthorized)
			return nil
		case errors.Is(err, domain.ErrRateLimited):
			var rl *domain.RateLimitError
			if errors.As(err, &rl) {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(rl.Wait.Seconds()))))
			}
			renderSecondFactor(w, req, a, ret, token, err.Error()+".", http.StatusTooManyRequests)
			return nil
		case errors.Is(err, domain.ErrUnauthenticated):
			renderSecondFactor(w, req, a, ret, token, "Invalid code. Try the current code from your authenticator app, or a recovery code.", http.StatusUnauthorized)
			return nil
		case err != nil:
			return err
		}
		finishLogin(w, req, a, res, ret)
		return nil
	}), api.Public(), api.Internal())

	r.Handle("GET "+oauth.StylesheetPath, func(w http.ResponseWriter, req *http.Request) error {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(oauth.Stylesheet())
		return nil
	}, api.Public(), api.Internal())

	r.Handle("POST /oauth/token", on(func(w http.ResponseWriter, req *http.Request) error {
		form, e := readForm(w, req)
		if e != nil {
			writeOAuthError(w, e)
			return nil
		}
		resp, e := a.OAuth.Token(req.Context(), req, form)
		if e != nil {
			if e.Code == "invalid_client" && req.Header.Get("Authorization") != "" {
				w.Header().Set("WWW-Authenticate", `Basic realm="quipu"`)
			}
			writeOAuthError(w, e)
			return nil
		}
		noStore(w)
		api.WriteJSON(w, http.StatusOK, resp)
		return nil
	}), api.Public())

	r.Handle("POST /oauth/revoke", on(func(w http.ResponseWriter, req *http.Request) error {
		form, e := readForm(w, req)
		if e == nil {
			e = a.OAuth.Revoke(req.Context(), req, form)
		}
		if e != nil {
			writeOAuthError(w, e)
			return nil
		}
		noStore(w)
		w.WriteHeader(http.StatusOK)
		return nil
	}), api.Public())

	r.Handle("POST "+AgentKeyPath, on(func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("creating agent API keys")
		}
		var in AgentKeyRequest
		if req.ContentLength != 0 {
			if err := api.DecodeJSON(w, req, &in); err != nil {
				return err
			}
		}
		k, err := a.OAuth.IssueAgentKey(req.Context(), api.PrincipalFrom(req.Context()), in.Name)
		if err != nil {
			return err
		}
		noStore(w)
		api.WriteJSON(w, http.StatusCreated, k)
		return nil
	}))

	r.Handle("GET /v1/agents/{id}/oauth-grants", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if _, err := a.Agents.Owned(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		list, err := a.OAuth.ListGrants(req.Context(), p, req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, GrantsResponse{Items: list})
		return nil
	})

	r.Handle("DELETE /v1/agents/{id}/oauth-grants/{grant_id}", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if _, err := a.Agents.Owned(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		if err := a.OAuth.RevokeGrant(req.Context(), p, req.PathValue("id"), req.PathValue("grant_id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

// ---- helpers ----

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

func writeOAuthError(w http.ResponseWriter, e *oauth.Error) {
	noStore(w)
	if e.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "60")
	}
	status := e.Status
	if status == 0 {
		status = http.StatusBadRequest
	}
	api.WriteJSON(w, status, e)
}

// readForm parses an application/x-www-form-urlencoded body (parameters in
// the query string are ignored, as RFC 6749 requires for the token
// endpoint).
func readForm(w http.ResponseWriter, req *http.Request) (url.Values, *oauth.Error) {
	if ct := req.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		return nil, &oauth.Error{Status: 400, Code: "invalid_request", Description: "Content-Type must be application/x-www-form-urlencoded"}
	}
	req.Body = http.MaxBytesReader(w, req.Body, maxFormBytes)
	if err := req.ParseForm(); err != nil {
		return nil, &oauth.Error{Status: 400, Code: "invalid_request", Description: "malformed form body"}
	}
	return req.PostForm, nil
}

// authError answers a failed authorization request: back to the client
// when its redirect URI is trusted, otherwise an error page.
func authError(w http.ResponseWriter, req *http.Request, ae *oauth.AuthError) {
	if ae.Redirect {
		http.Redirect(w, req, ae.RedirectURL(), http.StatusFound)
		return
	}
	status := ae.Status
	if status < 400 {
		status = http.StatusBadRequest
	}
	oauth.RenderMessage(w, status, "Cannot authorize this client", ae.Description, ae.Code)
}

// webSession returns the signed-in user of the Web session cookie.
func webSession(req *http.Request, a *app.App) (*domain.Principal, *service.WebSession) {
	c, err := req.Cookie(authapi.CookieName)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	p, sess, err := a.Sessions.Authenticate(req.Context(), c.Value)
	if err != nil {
		return nil, nil
	}
	return p, sess
}

// sameOrigin rejects cross-site form posts: Sec-Fetch-Site must not be
// cross-site and Origin, when sent, must match the Host (api.SameOrigin,
// shared with the JSON login).
func sameOrigin(req *http.Request) bool { return api.SameOrigin(req, "") }

func equal(a, b string) bool {
	return a != "" && b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// clientIP is the client address (see internal/clientip).
func clientIP(req *http.Request) string { return clientip.FromRequest(req) }

func dedupe(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// finishLogin sets the session cookie after a successful sign-in and
// continues to the authorization request, unless the account must first be
// set up in the Web UI (password change, two-factor enrolment).
func finishLogin(w http.ResponseWriter, req *http.Request, a *app.App, res *service.LoginResult, ret string) {
	authapi.SetSessionCookie(w, req, a, res.Token, res.Session.HardExpiresAt)
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: "", Path: "/oauth/login", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: authapi.SecureRequest(req, a)})
	if len(res.Session.RequiredActions) > 0 {
		renderAccountSetup(w, res.Session)
		return
	}
	http.Redirect(w, req, ret, http.StatusSeeOther)
}

// renderAccountSetup tells a user who must change their password or set up
// two-factor authentication to do that in the Web UI first.
func renderAccountSetup(w http.ResponseWriter, sess *service.WebSession) {
	msg := "You must change your password before connecting clients."
	if sess.RequiredActions[0] == service.ActionEnroll2FA {
		msg = "This server requires two-factor authentication. Set it up before connecting clients."
	}
	oauth.Render(w, http.StatusForbidden, "setup", oauth.MessagePage{Title: "Finish setting up your account", Message: msg})
}

// csrfPair sets a fresh double-submit CSRF cookie for the sign-in forms and
// returns its value.
func csrfPair(w http.ResponseWriter, req *http.Request, a *app.App) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: token, Path: "/oauth/login", MaxAge: 900, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: authapi.SecureRequest(req, a)})
	return token
}

func renderSecondFactor(w http.ResponseWriter, req *http.Request, a *app.App, ret, mfaToken, msg string, status int) {
	oauth.Render(w, status, "login_2fa", oauth.SecondFactorPage{Return: ret, CSRF: csrfPair(w, req, a), MFAToken: mfaToken, Error: msg})
}

func renderLogin(w http.ResponseWriter, req *http.Request, a *app.App, ret, username, msg string, status int) {
	token := csrfPair(w, req, a)
	data := oauth.LoginPage{Return: ret, CSRF: token, Error: msg, Username: username}
	if u, err := url.Parse(ret); err == nil {
		if id := u.Query().Get("client_id"); id != "" && !strings.HasPrefix(id, "https://") {
			if c, e := a.OAuth.LookupClient(req.Context(), id); e == nil {
				data.ClientName = c.DisplayName()
			}
		} else if id != "" {
			data.ClientName = id
		}
	}
	oauth.Render(w, status, "login", data)
}

func renderConsent(w http.ResponseWriter, req *http.Request, a *app.App, ar *oauth.AuthRequest, user *domain.Principal, csrf, msg string, status int) {
	ctx := req.Context()
	page := oauth.ConsentPage{
		Username: user.Username, ClientName: ar.Client.DisplayName(), ClientID: ar.Client.ID, ClientURI: ar.Client.ClientURI,
		RedirectURI: ar.RedirectURI, CSRF: csrf, Error: msg, AgentKeyRequested: ar.AgentKey,
	}
	switch ar.Client.Kind {
	case oauth.KindBuiltin:
		page.ClientKind = "built in (Quipu)"
	case oauth.KindDynamic:
		page.ClientKind = "dynamically registered, " + ar.Client.CreatedAt.Format("2006-01-02 15:04 UTC")
	case oauth.KindMetadataDocument:
		page.ClientKind = "client metadata document (the client ID is its URL)"
	}
	if u, err := url.Parse(ar.RedirectURI); err == nil {
		page.RedirectHost = u.Host
		page.Loopback = oauth.IsLoopbackHost(u.Hostname())
	}
	page.RequestedScopes = strings.Fields(ar.Values.Get("scope"))
	for _, k := range oauth.AuthParams {
		if v := ar.Values.Get(k); v != "" {
			page.Hidden = append(page.Hidden, oauth.Hidden{Name: k, Value: v})
		}
	}
	for _, name := range oauth.PermScopes {
		bit, err := domain.ParsePerm(name)
		if err != nil {
			continue
		}
		page.Perms = append(page.Perms, oauth.PermChoice{Name: name, Desc: oauth.PermDescriptions[name],
			Checked: oauth.DefaultScope.Has(bit), Requested: ar.Perms.Has(bit)})
	}
	if list, err := a.Projects.List(ctx, user); err == nil {
		for _, pa := range list {
			if pa.Project.Archived() {
				continue
			}
			kind := "personal"
			if pa.Project.Kind == domain.ProjectTeam {
				kind = "team"
			}
			page.Projects = append(page.Projects, oauth.ProjectChoice{ID: pa.Project.ID, Name: pa.Project.Name, Kind: kind,
				Note: "your access: " + strings.Join(pa.Perms.Strings(), ", "), Checked: pa.Project.Kind == domain.ProjectPersonal})
		}
	}
	names := map[string]bool{}
	if list, err := a.Agents.List(ctx, user); err == nil {
		for _, ag := range list {
			names[ag.Name] = true
			if ag.DisabledAt == nil {
				page.Agents = append(page.Agents, oauth.AgentChoice{ID: ag.ID, Name: ag.Name, Harness: ag.Harness})
			}
		}
	}
	name := ar.AgentName
	if name == "" {
		name = ar.Client.DisplayName()
	}
	if names[name] {
		for i := 2; i < 100; i++ {
			if n := name + " " + strconv.Itoa(i); !names[n] {
				name = n
				break
			}
		}
	}
	page.NewAgentName = name
	oauth.Render(w, status, "consent", page, ar.RedirectURI)
}
