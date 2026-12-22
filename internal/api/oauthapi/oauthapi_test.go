package oauthapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/oauth"
	"github.com/evilgaoshu/quipu/internal/store"
)

// ---- helpers ----

type browser struct {
	t *testing.T
	e *apitest.Env
	c *http.Client
}

// newBrowser returns a cookie-keeping client that does not follow
// redirects, signed in as alice when login is true.
func newBrowser(t *testing.T, e *apitest.Env, login bool) *browser {
	jar, _ := cookiejar.New(nil)
	b := &browser{t: t, e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
	if login {
		resp := b.do("POST", "/v1/auth/login", "application/json", `{"username":"alice","password":"`+apitest.Password+`"}`, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("login: %d", resp.StatusCode)
		}
	}
	return b
}

func (b *browser) do(method, target, ctype, body string, hdr http.Header) *http.Response {
	b.t.Helper()
	if strings.HasPrefix(target, "/") {
		target = b.e.Server.URL + target
	}
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, vs := range hdr {
		req.Header[k] = vs
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

var hiddenRE = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// hidden extracts the consent form's hidden fields.
func hidden(page string) url.Values {
	v := url.Values{}
	for _, m := range hiddenRE.FindAllStringSubmatch(page, -1) {
		v.Set(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	return v
}

func pkce() (verifier, challenge string) {
	verifier = strings.Repeat("v", 20) + "-verifier_0123456789.abcdefghij~"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func register(t *testing.T, e *apitest.Env, body string) (int, map[string]any) {
	t.Helper()
	b := newBrowser(t, e, false)
	resp := b.do("POST", "/oauth/register", "application/json", body, nil)
	var out map[string]any
	_ = json.Unmarshal([]byte(readBody(t, resp)), &out)
	return resp.StatusCode, out
}

func registerClient(t *testing.T, e *apitest.Env, redirect string) string {
	t.Helper()
	st, out := register(t, e, `{"client_name":"Test Client","redirect_uris":["`+redirect+`"]}`)
	if st != 201 {
		t.Fatalf("register: %d %v", st, out)
	}
	return out["client_id"].(string)
}

func authURL(e *apitest.Env, clientID, redirect, challenge string, extra url.Values) string {
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "state": {"st-123"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "scope": {"read inject write"},
		"resource": {e.Server.URL + "/mcp"}}
	for k, v := range extra {
		q[k] = v
	}
	return "/oauth/authorize?" + q.Encode()
}

// consent opens the consent page, lets edit change the form and submits it.
func (b *browser) consent(target string, edit func(url.Values)) *http.Response {
	b.t.Helper()
	resp := b.do("GET", target, "", "", nil)
	page := readBody(b.t, resp)
	if resp.StatusCode != 200 {
		b.t.Fatalf("consent page: %d %s", resp.StatusCode, page)
	}
	form := hidden(page)
	form.Set("action", "approve")
	form.Set("agent_mode", "new")
	form.Set("agent_name", "oauth-agent-"+strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", ""))
	form.Set("project", b.e.Project.ID)
	form["perm"] = []string{"read", "inject"}
	if edit != nil {
		edit(form)
	}
	return b.do("POST", "/oauth/authorize", "application/x-www-form-urlencoded", form.Encode(),
		http.Header{"Origin": {b.e.Server.URL}, "Sec-Fetch-Site": {"same-origin"}})
}

func redirectQuery(t *testing.T, resp *http.Response) url.Values {
	t.Helper()
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound {
		t.Fatalf("want a redirect, got %d", resp.StatusCode)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func tokenReq(t *testing.T, e *apitest.Env, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.Post(e.Server.URL+"/oauth/token", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal([]byte(readBody(t, resp)), &out)
	if resp.StatusCode == 200 && resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("token response without Cache-Control: no-store")
	}
	return resp.StatusCode, out
}

// grantFlow runs register + consent + code exchange and returns the client
// id, the token response and the code.
func grantFlow(t *testing.T, e *apitest.Env, edit func(url.Values)) (string, map[string]any) {
	t.Helper()
	redirect := "http://127.0.0.1:43123/cb"
	cid := registerClient(t, e, redirect)
	verifier, challenge := pkce()
	b := newBrowser(t, e, true)
	q := redirectQuery(t, b.consent(authURL(e, cid, redirect, challenge, nil), edit))
	if q.Get("code") == "" || q.Get("state") != "st-123" || q.Get("iss") != e.Server.URL {
		t.Fatalf("redirect: %v", q)
	}
	st, tok := tokenReq(t, e, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {cid},
		"redirect_uri": {redirect}, "code_verifier": {verifier}, "resource": {e.Server.URL + "/mcp"}})
	if st != 200 {
		t.Fatalf("token: %d %v", st, tok)
	}
	return cid, tok
}

// mcpCall posts a JSON-RPC request to /mcp with a bearer token.
func mcpCall(t *testing.T, e *apitest.Env, token, method string, params any, host string) (*http.Response, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", e.Server.URL+"/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

func auditCount(t *testing.T, e *apitest.Env, action string) int {
	t.Helper()
	rows, err := e.App.Store.ListAudit(e.Ctx, store.AuditFilter{Actions: []string{action}, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// ---- tests ----

func TestMetadataAndChallenge(t *testing.T) {
	e := apitest.New(t)
	b := newBrowser(t, e, false)
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		var prm oauth.ProtectedResourceMetadata
		if err := json.Unmarshal([]byte(readBody(t, b.do("GET", p, "", "", nil))), &prm); err != nil {
			t.Fatal(err)
		}
		if prm.Resource != e.Server.URL+"/mcp" || len(prm.AuthorizationServers) != 1 || prm.AuthorizationServers[0] != e.Server.URL {
			t.Errorf("%s: %+v", p, prm)
		}
	}
	var asm oauth.ServerMetadata
	if err := json.Unmarshal([]byte(readBody(t, b.do("GET", "/.well-known/oauth-authorization-server", "", "", nil))), &asm); err != nil {
		t.Fatal(err)
	}
	if asm.Issuer != e.Server.URL || asm.CodeChallengeMethodsSupported[0] != "S256" || len(asm.CodeChallengeMethodsSupported) != 1 ||
		asm.RegistrationEndpoint != e.Server.URL+"/oauth/register" || !asm.AuthorizationResponseIssParameterSupported {
		t.Errorf("metadata: %+v", asm)
	}

	resp, _ := mcpCall(t, e, "", "tools/list", map[string]any{}, "")
	want := `Bearer resource_metadata="` + e.Server.URL + `/.well-known/oauth-protected-resource/mcp"`
	if resp.StatusCode != 401 || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), want) {
		t.Errorf("/mcp without token: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	resp, _ = mcpCall(t, e, "qpa_bogusbogusbogusbogusbogusbogusbogusbogus1", "tools/list", map[string]any{}, "")
	if resp.StatusCode != 401 || !strings.Contains(resp.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Errorf("/mcp with a bad token: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
}

func TestOAuthDisabled(t *testing.T) {
	e := apitest.New(t, func(c *config.Config) { c.OAuth.Enabled = false })
	b := newBrowser(t, e, false)
	if r := b.do("GET", "/.well-known/oauth-authorization-server", "", "", nil); r.StatusCode != 404 {
		t.Errorf("metadata with OAuth disabled: %d", r.StatusCode)
	}
	resp, _ := mcpCall(t, e, "", "tools/list", map[string]any{}, "")
	if resp.StatusCode != 401 || strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata") {
		t.Errorf("/mcp challenge with OAuth disabled: %q", resp.Header.Get("WWW-Authenticate"))
	}
}

func TestRegistrationValidation(t *testing.T) {
	e := apitest.New(t, func(c *config.Config) { c.OAuth.RegistrationRate = 3 })
	for _, bad := range []string{
		`{"redirect_uris":["http://example.com/cb"]}`,       // http, not loopback
		`{"redirect_uris":["myapp://cb"]}`,                  // custom scheme
		`{"redirect_uris":["https://example.com/cb#frag"]}`, // fragment
		`{"redirect_uris":[]}`,
	} {
		if st, out := register(t, e, bad); st != 400 || out["error"] != "invalid_redirect_uri" {
			t.Errorf("%s: %d %v", bad, st, out)
		}
	}
	st, out := register(t, e, `{"redirect_uris":["https://example.com/cb"],"token_endpoint_auth_method":"client_secret_basic"}`)
	if st != 201 || out["client_secret"] == nil || !strings.HasPrefix(out["client_secret"].(string), "qps_") {
		t.Fatalf("confidential registration: %d %v", st, out)
	}
	registerClient(t, e, "http://localhost:9999/cb")
	registerClient(t, e, "http://127.0.0.1/cb")
	if st, out := register(t, e, `{"redirect_uris":["http://127.0.0.1/cb"]}`); st != 429 || out["error"] != "too_many_requests" {
		t.Errorf("rate limit: %d %v", st, out)
	}

	e2 := apitest.New(t, func(c *config.Config) { c.OAuth.DynamicRegistration = false })
	if st, out := register(t, e2, `{"redirect_uris":["http://127.0.0.1/cb"]}`); st != 403 || out["error"] != "access_denied" {
		t.Errorf("disabled registration: %d %v", st, out)
	}
}

func TestAuthorizationCodeFlow(t *testing.T) {
	e := apitest.New(t)
	redirect := "http://127.0.0.1:50001/callback"
	cid := registerClient(t, e, redirect)
	verifier, challenge := pkce()
	target := authURL(e, cid, redirect, challenge, nil)

	// Not signed in: to the sign-in page and back.
	b := newBrowser(t, e, false)
	resp := b.do("GET", target, "", "", nil)
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != 302 || !strings.HasPrefix(loc, "/oauth/login?return=") {
		t.Fatalf("unauthenticated authorize: %d %s", resp.StatusCode, loc)
	}
	resp = b.do("GET", loc, "", "", nil)
	page := readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
		resp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(page, "Test Client") || strings.Contains(page, "<script") {
		t.Fatalf("login page: %d %v", resp.StatusCode, resp.Header)
	}
	form := hidden(page)
	// Without the CSRF cookie/field pair the sign-in is refused.
	bad := url.Values{"return": {form.Get("return")}, "csrf": {"nope"}, "username": {"alice"}, "password": {apitest.Password}}
	if r := b.do("POST", "/oauth/login", "application/x-www-form-urlencoded", bad.Encode(), nil); r.StatusCode != 403 {
		t.Errorf("login without CSRF: %d", r.StatusCode)
	}
	resp = b.do("GET", loc, "", "", nil)
	form = hidden(readBody(t, resp))
	form.Set("username", "alice")
	form.Set("password", "wrong")
	if r := b.do("POST", "/oauth/login", "application/x-www-form-urlencoded", form.Encode(), nil); r.StatusCode != 401 {
		t.Errorf("wrong password: %d", r.StatusCode)
	}
	resp = b.do("GET", loc, "", "", nil)
	form = hidden(readBody(t, resp))
	form.Set("username", "alice")
	form.Set("password", apitest.Password)
	resp = b.do("POST", "/oauth/login", "application/x-www-form-urlencoded", form.Encode(), nil)
	resp.Body.Close()
	if resp.StatusCode != 303 || resp.Header.Get("Location") != target {
		t.Fatalf("login: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Consent page: frame protection, client details, defaults.
	resp = b.do("GET", target, "", "", nil)
	page = readBody(t, resp)
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "form-action 'self' http://127.0.0.1:50001") {
		t.Errorf("consent CSP: %q", csp)
	}
	for _, s := range []string{"Test Client", "127.0.0.1:50001", `value="read" checked`, `value="inject" checked`} {
		if !strings.Contains(page, s) {
			t.Errorf("consent page lacks %q", s)
		}
	}
	if strings.Contains(page, `value="write" checked`) {
		t.Error("write must not be preselected")
	}
	if !strings.Contains(page, `value="sessions"`) || strings.Contains(page, `value="sessions" checked`) {
		t.Error("sessions must be listed on consent page and unchecked by default")
	}

	// CSRF and cross-site posts are refused.
	f := hidden(page)
	f.Set("action", "approve")
	f.Set("csrf", "forged")
	if r := b.do("POST", "/oauth/authorize", "application/x-www-form-urlencoded", f.Encode(), nil); r.StatusCode != 403 {
		t.Errorf("forged csrf: %d", r.StatusCode)
	}
	f = hidden(page)
	f.Set("action", "approve")
	if r := b.do("POST", "/oauth/authorize", "application/x-www-form-urlencoded", f.Encode(),
		http.Header{"Sec-Fetch-Site": {"cross-site"}}); r.StatusCode != 403 {
		t.Errorf("cross-site post: %d", r.StatusCode)
	}

	q := redirectQuery(t, b.consent(target, nil))
	if q.Get("state") != "st-123" || q.Get("iss") != e.Server.URL || !strings.HasPrefix(q.Get("code"), "qpc_") {
		t.Fatalf("redirect: %v", q)
	}
	code := q.Get("code")

	// PKCE failure, redirect_uri mismatch, wrong client.
	exch := func(mod func(url.Values)) (int, map[string]any) {
		v := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {cid}, "redirect_uri": {redirect},
			"code_verifier": {verifier}, "resource": {e.Server.URL + "/mcp"}}
		mod(v)
		return tokenReq(t, e, v)
	}
	if st, out := exch(func(v url.Values) { v.Set("code_verifier", strings.Repeat("x", 50)) }); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("wrong verifier: %d %v", st, out)
	}
	if st, out := exch(func(v url.Values) { v.Set("redirect_uri", "http://127.0.0.1:50002/callback") }); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("other redirect_uri: %d %v", st, out)
	}
	if st, out := exch(func(v url.Values) { v.Set("resource", "https://other.example/mcp") }); st != 400 || out["error"] != "invalid_target" {
		t.Errorf("other resource: %d %v", st, out)
	}
	if st, out := exch(func(v url.Values) { v.Set("client_id", "qpcl_unknown") }); st != 401 || out["error"] != "invalid_client" {
		t.Errorf("unknown client: %d %v", st, out)
	}
	st, tok := exch(func(url.Values) {})
	if st != 200 || tok["token_type"] != "Bearer" || !strings.HasPrefix(tok["access_token"].(string), "qpa_") ||
		!strings.HasPrefix(tok["refresh_token"].(string), "qpr_") || tok["scope"] != "read inject" || tok["expires_in"].(float64) != 3600 {
		t.Fatalf("token: %d %v", st, tok)
	}
	access := tok["access_token"].(string)

	// The token works at /mcp ...
	resp, body := mcpCall(t, e, access, "tools/call", map[string]any{"name": "project_list", "arguments": map[string]any{}}, "")
	if resp.StatusCode != 200 || !strings.Contains(body, e.Project.ID) {
		t.Fatalf("mcp project_list: %d %s", resp.StatusCode, body)
	}
	// ... but not on /v1 (another audience), nor for another host name.
	r := e.Bearer(access).Do("GET", "/v1/projects", nil)
	r.WantError(401, "unauthenticated")
	if resp, _ := mcpCall(t, e, access, "tools/list", map[string]any{}, "localhost:1"); resp.StatusCode != 401 {
		t.Errorf("token for another audience accepted: %d", resp.StatusCode)
	}

	// Code replay fails and revokes what the code produced.
	if st, out := exch(func(url.Values) {}); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("code replay: %d %v", st, out)
	}
	if resp, _ := mcpCall(t, e, access, "tools/list", map[string]any{}, ""); resp.StatusCode != 401 {
		t.Errorf("access token after code replay: %d", resp.StatusCode)
	}
	for _, a := range []string{"oauth.authorize", "oauth.token_issue", "oauth.code_replay", "oauth.client_register"} {
		if auditCount(t, e, a) == 0 {
			t.Errorf("no %s audit entry", a)
		}
	}
}

func TestAuthorizeRequestValidation(t *testing.T) {
	e := apitest.New(t)
	redirect := "http://127.0.0.1:50001/callback"
	cid := registerClient(t, e, redirect)
	_, challenge := pkce()
	b := newBrowser(t, e, true)

	// Untrusted client or redirect URI: an error page, never a redirect.
	for name, target := range map[string]string{
		"unknown client":   authURL(e, "qpcl_nope", redirect, challenge, nil),
		"other redirect":   authURL(e, cid, "https://evil.example/cb", challenge, nil),
		"other path":       authURL(e, cid, "http://127.0.0.1:50001/other", challenge, nil),
		"localhost vs 127": authURL(e, cid, "http://localhost:50001/callback", challenge, nil),
	} {
		resp := b.do("GET", target, "", "", nil)
		resp.Body.Close()
		if resp.StatusCode != 400 || resp.Header.Get("Location") != "" {
			t.Errorf("%s: %d %s", name, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// A loopback redirect may use another port (RFC 8252).
	if r := b.do("GET", authURL(e, cid, "http://127.0.0.1:61000/callback", challenge, nil), "", "", nil); r.StatusCode != 200 {
		t.Errorf("loopback port change: %d", r.StatusCode)
	}
	// Errors after the redirect URI is trusted go back to the client.
	for name, tc := range map[string]struct {
		extra url.Values
		code  string
	}{
		"no PKCE":       {url.Values{"code_challenge": {""}}, "invalid_request"},
		"plain PKCE":    {url.Values{"code_challenge_method": {"plain"}}, "invalid_request"},
		"token flow":    {url.Values{"response_type": {"token"}}, "unsupported_response_type"},
		"other target":  {url.Values{"resource": {"https://other.example/mcp"}}, "invalid_target"},
		"repeated parm": {url.Values{"state": {"a", "b"}}, ""},
	} {
		resp := b.do("GET", authURL(e, cid, redirect, challenge, tc.extra), "", "", nil)
		resp.Body.Close()
		if tc.code == "" {
			if resp.StatusCode != 400 {
				t.Errorf("%s: %d", name, resp.StatusCode)
			}
			continue
		}
		u, _ := url.Parse(resp.Header.Get("Location"))
		if resp.StatusCode != 302 || u.Query().Get("error") != tc.code || u.Query().Get("iss") != e.Server.URL {
			t.Errorf("%s: %d %s", name, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// Deny.
	q := redirectQuery(t, b.consent(authURL(e, cid, redirect, challenge, nil), func(v url.Values) { v.Set("action", "deny") }))
	if q.Get("error") != "access_denied" || q.Get("state") != "st-123" || q.Get("code") != "" {
		t.Errorf("deny: %v", q)
	}
	// Open redirect: the sign-in page only returns to the authorization endpoint.
	for _, ret := range []string{"https://evil.example/", "//evil.example/oauth/authorize?x", "/v1/projects", "/oauth/authorize/../x?"} {
		resp := b.do("GET", "/oauth/login?return="+url.QueryEscape(ret), "", "", nil)
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("return=%s: %d", ret, resp.StatusCode)
		}
	}
}

func TestExpiredCode(t *testing.T) {
	e := apitest.New(t)
	redirect := "http://127.0.0.1:50001/callback"
	cid := registerClient(t, e, redirect)
	verifier, challenge := pkce()
	b := newBrowser(t, e, true)
	q := redirectQuery(t, b.consent(authURL(e, cid, redirect, challenge, nil), nil))
	e.App.OAuth.Now = func() time.Time { return domain.Now().Add(oauth.CodeTTL + time.Second) }
	defer func() { e.App.OAuth.Now = domain.Now }()
	st, out := tokenReq(t, e, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {cid},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	if st != 400 || out["error"] != "invalid_grant" || !strings.Contains(out["error_description"].(string), "expired") {
		t.Errorf("expired code: %d %v", st, out)
	}
}

func TestRefreshRotationAndReplay(t *testing.T) {
	e := apitest.New(t)
	cid, tok := grantFlow(t, e, nil)
	r1, a1 := tok["refresh_token"].(string), tok["access_token"].(string)

	st, tok2 := tokenReq(t, e, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {cid}})
	if st != 200 || tok2["refresh_token"] == r1 {
		t.Fatalf("refresh: %d %v", st, tok2)
	}
	r2, a2 := tok2["refresh_token"].(string), tok2["access_token"].(string)
	if resp, _ := mcpCall(t, e, a2, "tools/list", map[string]any{}, ""); resp.StatusCode != 200 {
		t.Fatalf("new access token: %d", resp.StatusCode)
	}
	// Scope can only narrow.
	if st, out := tokenReq(t, e, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r2}, "client_id": {cid}, "scope": {"read write"}}); st != 400 || out["error"] != "invalid_scope" {
		t.Errorf("widening scope: %d %v", st, out)
	}
	// Another client cannot use it.
	other := registerClient(t, e, "http://127.0.0.1/cb")
	if st, out := tokenReq(t, e, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r2}, "client_id": {other}}); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("other client: %d %v", st, out)
	}
	// Replaying the rotated refresh token revokes the whole chain.
	if st, out := tokenReq(t, e, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {cid}}); st != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("replay: %d %v", st, out)
	}
	if st, out := tokenReq(t, e, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r2}, "client_id": {cid}}); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("chain not revoked after replay: %d %v", st, out)
	}
	for _, a := range []string{a1, a2} {
		if resp, _ := mcpCall(t, e, a, "tools/list", map[string]any{}, ""); resp.StatusCode != 401 {
			t.Errorf("access token survived a replay: %d", resp.StatusCode)
		}
	}
	if auditCount(t, e, "oauth.refresh_replay") != 1 {
		t.Error("no oauth.refresh_replay audit entry")
	}
	// A refresh token is not an access token.
	if resp, _ := mcpCall(t, e, r2, "tools/list", map[string]any{}, ""); resp.StatusCode != 401 {
		t.Errorf("refresh token as bearer: %d", resp.StatusCode)
	}
}

func TestRevocationAndGrantManagement(t *testing.T) {
	e := apitest.New(t)
	cid, tok := grantFlow(t, e, nil)
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)

	// RFC 7009: revoking the refresh token ends the chain.
	resp, err := http.PostForm(e.Server.URL+"/oauth/revoke", url.Values{"token": {refresh}, "client_id": {cid}})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("revoke: %v %v", err, resp)
	}
	if resp, _ := mcpCall(t, e, access, "tools/list", map[string]any{}, ""); resp.StatusCode != 401 {
		t.Errorf("access token after revoking its refresh token: %d", resp.StatusCode)
	}
	if resp, _ := http.PostForm(e.Server.URL+"/oauth/revoke", url.Values{"token": {"qpr_unknown"}, "client_id": {cid}}); resp.StatusCode != 200 {
		t.Errorf("unknown token: %d", resp.StatusCode)
	}

	// The agent's owner lists and revokes authorizations over REST.
	cid2, tok2 := grantFlow(t, e, nil)
	p, err := e.App.OAuth.AuthenticateAccess(e.Ctx, tok2["access_token"].(string), e.Server.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	alice := e.Login("alice", apitest.Password)
	var list struct {
		Items []oauth.GrantView `json:"items"`
	}
	alice.Do("GET", "/v1/agents/"+p.AgentID+"/oauth-grants", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].ClientID != cid2 || list.Items[0].ActiveTokens != 2 || list.Items[0].ClientName != "Test Client" {
		t.Fatalf("grants: %+v", list.Items)
	}
	// Other users and agents cannot see them.
	bob, _ := e.User("bob")
	_ = bob
	e.Login("bob", apitest.Password).Do("GET", "/v1/agents/"+p.AgentID+"/oauth-grants", nil).WantError(404, "not_found")
	_, key := e.Agent(e.Alice, "keyed", domain.PermRead, e.Project)
	e.Bearer(key).Do("GET", "/v1/agents/"+p.AgentID+"/oauth-grants", nil).WantError(403, "forbidden")

	alice.Do("DELETE", "/v1/agents/"+p.AgentID+"/oauth-grants/"+list.Items[0].ID, nil).Want(204)
	if resp, _ := mcpCall(t, e, tok2["access_token"].(string), "tools/list", map[string]any{}, ""); resp.StatusCode != 401 {
		t.Errorf("access token after revoking the grant: %d", resp.StatusCode)
	}
	if st, _ := tokenReq(t, e, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2["refresh_token"].(string)}, "client_id": {cid2}}); st != 400 {
		t.Errorf("refresh after revoking the grant: %d", st)
	}
	if auditCount(t, e, "oauth.grant_revoke") != 1 || auditCount(t, e, "oauth.token_revoke") != 1 {
		t.Error("missing revocation audit entries")
	}
}

func TestScopeCapsAnExistingAgent(t *testing.T) {
	e := apitest.New(t)
	agentID, _ := e.Agent(e.Alice, "laptop", domain.PermRead|domain.PermInject|domain.PermWrite|domain.PermUpdate, e.Project)
	_, tok := grantFlow(t, e, func(v url.Values) {
		v.Set("agent_mode", "existing")
		v.Set("agent_id", agentID)
		v["perm"] = []string{"read"}
	})
	p, err := e.App.OAuth.AuthenticateAccess(e.Ctx, tok["access_token"].(string), e.Server.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if p.AgentID != agentID {
		t.Fatalf("bound to %s, want %s", p.AgentID, agentID)
	}
	list, err := e.App.Projects.List(e.Ctx, p)
	if err != nil || len(list) != 1 {
		t.Fatalf("projects: %v %v", list, err)
	}
	if list[0].Perms != domain.PermRead {
		t.Errorf("token perms %v, want read only (grant has read,inject,write,update)", list[0].Perms)
	}
	// The agent's grant was kept (and only gained bits).
	gs, _ := e.App.Grants.List(e.Ctx, e.Alice, agentID)
	if len(gs) != 1 || !gs[0].Perms.Has(domain.PermWrite) {
		t.Errorf("existing grant changed: %+v", gs)
	}
	// MCP write is refused for the read-only token.
	resp, body := mcpCall(t, e, tok["access_token"].(string), "tools/call", map[string]any{"name": "memory_add",
		"arguments": map[string]any{"content": "OAuth tokens never exceed their scope", "kind": "fact", "project": e.Project.ID}}, "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"isError":true`) {
		t.Errorf("memory_add with a read-only token: %d %s", resp.StatusCode, body)
	}
}

func TestAgentKeyForQuipuLogin(t *testing.T) {
	e := apitest.New(t)
	verifier, challenge := pkce()
	redirect := "http://127.0.0.1:47000/callback"
	b := newBrowser(t, e, true)
	target := authURL(e, oauth.BuiltinCLIClient, redirect, challenge, url.Values{"scope": {"read inject agent_key"}, "quipu_agent": {"laptop"}})
	resp := b.do("GET", target, "", "", nil)
	page := readBody(t, resp)
	if !strings.Contains(page, `value="laptop"`) || !strings.Contains(page, `name="agent_key"`) {
		t.Fatalf("consent page for quipu-cli lacks the agent name or the key option")
	}
	q := redirectQuery(t, b.consent(target, func(v url.Values) { v.Set("agent_name", "laptop"); v.Set("agent_key", "1") }))
	st, tok := tokenReq(t, e, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {oauth.BuiltinCLIClient},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	if st != 200 || tok["scope"] != "read inject agent_key" {
		t.Fatalf("token: %d %v", st, tok)
	}
	access := tok["access_token"].(string)
	post := func() *apitest.Response {
		return e.Bearer(access).Do("POST", "/oauth/agent-key", map[string]string{"name": "quipu login test"})
	}
	var k oauth.AgentKey
	post().Want(201).JSON(&k)
	if !strings.HasPrefix(k.APIKey, "qp_") || k.AgentName != "laptop" || k.Username != "alice" {
		t.Fatalf("agent key: %+v", k)
	}
	var me struct {
		Agent *domain.Agent `json:"agent"`
	}
	e.Bearer(k.APIKey).Do("GET", "/v1/auth/me", nil).Want(200).JSON(&me)
	if me.Agent == nil || me.Agent.ID != k.AgentID {
		t.Fatalf("the key does not authenticate as the agent: %+v", me)
	}
	post().WantError(403, "forbidden") // once per authorization
	// An API key cannot call it, nor a token without agent_key.
	e.Bearer(k.APIKey).Do("POST", "/oauth/agent-key", nil).WantError(403, "forbidden")
	_, tok2 := grantFlow(t, e, nil)
	e.Bearer(tok2["access_token"].(string)).Do("POST", "/oauth/agent-key", nil).WantError(403, "forbidden")
	// Third-party clients cannot obtain agent_key at all.
	if strings.Contains(tok2["scope"].(string), "agent_key") {
		t.Error("agent_key granted to a third-party client")
	}
	// quipu logout revokes the key through the revocation endpoint.
	resp, _ = http.PostForm(e.Server.URL+"/oauth/revoke", url.Values{"token": {k.APIKey}, "token_type_hint": {"api_key"}})
	if resp.StatusCode != 200 {
		t.Fatalf("revoke api key: %d", resp.StatusCode)
	}
	e.Bearer(k.APIKey).Do("GET", "/v1/auth/me", nil).WantError(401, "unauthenticated")
}

func TestClientIDMetadataDocument(t *testing.T) {
	e := apitest.New(t)
	redirect := "http://127.0.0.1:47001/callback"
	var docURL string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/client.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": docURL, "client_name": "Metadata Client",
				"redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none"})
		case "/wrong.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "https://elsewhere.example/c.json", "client_name": "X",
				"redirect_uris": []string{redirect}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	docURL = ts.URL + "/client.json"
	e.App.OAuth.HTTPClient = ts.Client()

	verifier, challenge := pkce()
	b := newBrowser(t, e, true)
	q := redirectQuery(t, b.consent(authURL(e, docURL, redirect, challenge, nil), nil))
	st, tok := tokenReq(t, e, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "client_id": {docURL},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	if st != 200 {
		t.Fatalf("token: %d %v", st, tok)
	}
	resp := b.do("GET", authURL(e, ts.URL+"/wrong.json", redirect, challenge, nil), "", "", nil)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("mismatched client_id document: %d", resp.StatusCode)
	}
	// Without the test client, private and loopback addresses are refused.
	e.App.OAuth.HTTPClient = nil
	resp = b.do("GET", authURL(e, ts.URL+"/other.json", redirect, challenge, nil), "", "", nil)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("loopback metadata document fetched: %d", resp.StatusCode)
	}
}

func TestOAuthSessionsScopeConsentAndLegacyToken(t *testing.T) {
	e := apitest.New(t)
	redirect := "http://127.0.0.1:43124/cb"
	cid := registerClient(t, e, redirect)
	verifier, challenge := pkce()
	b := newBrowser(t, e, true)

	// Even when requested explicitly, sessions must start unchecked on consent page.
	target := authURL(e, cid, redirect, challenge, url.Values{"scope": {"read sessions"}})
	resp := b.do("GET", target, "", "", nil)
	page := readBody(t, resp)
	if !strings.Contains(page, `value="sessions"`) || strings.Contains(page, `value="sessions" checked`) {
		t.Fatalf("sessions checkbox must appear unchecked even when requested")
	}
	if !strings.Contains(page, "other agents&#39; sessions") && !strings.Contains(page, "other agents' sessions") {
		t.Errorf("consent page should explain what sessions grants: %s", page)
	}

	// Legacy token approving read/inject/write/update/delete never gets sessions.
	legacyCID, legacyTok := grantFlow(t, e, func(v url.Values) {
		v["perm"] = []string{"read", "inject", "write", "update", "delete"}
	})
	legacyP, err := e.App.OAuth.AuthenticateAccess(e.Ctx, legacyTok["access_token"].(string), e.Server.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if legacyP.OAuthScope.Has(domain.PermSessions) || legacyP.PermCap().Has(domain.PermSessions) {
		t.Fatalf("legacy OAuth token unexpectedly has sessions: %v", legacyP.OAuthScope)
	}
	// Refresh cannot widen a legacy token to add sessions.
	st, errBody := tokenReq(t, e, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {legacyTok["refresh_token"].(string)},
		"client_id":     {legacyCID},
		"scope":         {"read sessions"},
	})
	if st != 400 || errBody["error"] != "invalid_scope" {
		t.Errorf("refresh widening to sessions: %d %v", st, errBody)
	}

	// Explicitly ticking sessions grants it to the new token.
	q := redirectQuery(t, b.consent(target, func(v url.Values) {
		v["perm"] = []string{"read", "sessions"}
	}))
	st, tok := tokenReq(t, e, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {q.Get("code")},
		"client_id":     {cid},
		"redirect_uri":  {redirect},
		"code_verifier": {verifier},
		"resource":      {e.Server.URL + "/mcp"},
	})
	if st != 200 {
		t.Fatalf("token exchange: %d %v", st, tok)
	}
	p, err := e.App.OAuth.AuthenticateAccess(e.Ctx, tok["access_token"].(string), e.Server.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if !p.OAuthScope.Has(domain.PermRead | domain.PermSessions) {
		t.Fatalf("approved OAuth token scope = %v, want read,sessions", p.OAuthScope)
	}
}
