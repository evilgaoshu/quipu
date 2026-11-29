package auth_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

func sessionCookie(t *testing.T, r *apitest.Response) *http.Cookie {
	t.Helper()
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.Name == auth.CookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", auth.CookieName, r.Header)
	return nil
}

func TestLoginCookieAndMe(t *testing.T) {
	e := apitest.New(t)
	c := e.Anon()
	r := c.Do("POST", "/v1/auth/login", map[string]string{"username": "ALICE", "password": apitest.Password}).Want(200)
	ck := sessionCookie(t, r)
	if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" || ck.Secure || ck.MaxAge <= 0 {
		t.Errorf("cookie attributes: %+v", ck)
	}
	if !strings.HasPrefix(ck.Value, "qs_") || r.Contains(ck.Value) {
		t.Errorf("token must only be in the cookie: %s", r.Body)
	}
	var login struct {
		User      domain.User `json:"user"`
		CSRFToken string      `json:"csrf_token"`
	}
	r.JSON(&login)
	if login.User.Username != "alice" || !login.User.HasPassword || len(login.CSRFToken) < 32 {
		t.Errorf("login body: %s", r.Body)
	}
	// Only the hash of the token is stored.
	var n int
	e.Must(e.App.Store.DB().QueryRow(`SELECT count(*) FROM web_sessions WHERE token_hash = ?`, ck.Value).Scan(&n))
	if n != 0 {
		t.Error("plaintext session token stored")
	}

	var me struct {
		Principal domain.Principal `json:"principal"`
		User      domain.User      `json:"user"`
		CSRFToken string           `json:"csrf_token"`
	}
	c.Do("GET", "/v1/auth/me", nil).Want(200).JSON(&me)
	if me.Principal.Type != domain.ActorUser || me.User.ID != e.Alice.UserID || me.CSRFToken != login.CSRFToken {
		t.Errorf("me = %+v", me)
	}

	// Bearer principals get no csrf token.
	_, key := e.Agent(e.Alice, "laptop", domain.PermRead, e.Project)
	r = e.Bearer(key).Do("GET", "/v1/auth/me", nil).Want(200)
	if r.Contains("csrf_token") || !r.Contains(`"agent"`) {
		t.Errorf("agent me: %s", r.Body)
	}
}

func TestLoginFailures(t *testing.T) {
	e := apitest.New(t)
	for _, body := range []map[string]string{
		{"username": "alice", "password": "wrong-password"},
		{"username": "nobody", "password": apitest.Password},
		{"username": "", "password": ""},
	} {
		r := e.Anon().Do("POST", "/v1/auth/login", body).WantError(401, api.CodeUnauthenticated)
		if !r.Contains("invalid username or password") || r.Header.Get("Set-Cookie") != "" {
			t.Errorf("%v: %s", body, r.Body)
		}
	}
	// Users without a password cannot log in.
	_, err := e.App.Users.Create(e.Ctx, domain.SystemPrincipal(), service.CreateUserInput{Username: "bob"})
	e.Must(err)
	e.Anon().Do("POST", "/v1/auth/login", map[string]string{"username": "bob", "password": "anything-at-all"}).WantError(401, api.CodeUnauthenticated)
	e.Anon().Do("POST", "/v1/auth/login", `{"username":"alice"`).WantError(400, api.CodeInvalidJSON)
}

func TestLoginRateLimit(t *testing.T) {
	e := apitest.New(t)
	var last *apitest.Response
	for i := 0; i < 11; i++ {
		last = e.Anon().Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": "nope-nope-nope"})
	}
	last.WantError(429, api.CodeRateLimited)
	if last.Header.Get("Retry-After") == "" {
		t.Error("missing Retry-After")
	}
	// Even the right password is refused while limited.
	e.Anon().Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).WantError(429, api.CodeRateLimited)
}

func TestCSRF(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	token := c.CSRF

	// GET needs no token.
	c.CSRF = ""
	c.Do("GET", "/v1/projects", nil).Want(200)
	// Writes without or with a wrong token are refused.
	c.Do("POST", "/v1/projects", map[string]string{"name": "x"}).WantError(403, api.CodeCSRF)
	c.CSRF = "not-the-token"
	c.Do("POST", "/v1/projects", map[string]string{"name": "x"}).WantError(403, api.CodeCSRF)
	c.CSRF = token
	c.Do("POST", "/v1/projects", map[string]string{"name": "x"}).Want(201)

	// A token from another session does not work.
	other := e.Login("alice", apitest.Password)
	c.CSRF = other.CSRF
	c.Do("POST", "/v1/projects", map[string]string{"name": "y"}).WantError(403, api.CodeCSRF)

	// Bearer requests need no CSRF token.
	_, key := e.Agent(e.Alice, "w", domain.PermRead|domain.PermWrite, e.Project)
	e.Bearer(key).Do("POST", "/v1/projects/"+e.Project.ID+"/memories", map[string]string{"content": "c", "kind": "fact"}).Want(201)

	// The session cookie is not accepted on /mcp.
	c.CSRF = token
	c.Header.Set("Accept", "application/json, text/event-stream")
	c.Do("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).WantError(401, api.CodeUnauthenticated)
}

func TestLogoutAndExpiry(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	// Logout of a live session needs the CSRF token.
	token := c.CSRF
	c.CSRF = ""
	c.Do("POST", "/v1/auth/logout", nil).WantError(403, api.CodeCSRF)
	c.CSRF = token
	r := c.Do("POST", "/v1/auth/logout", nil).Want(204)
	if ck := sessionCookie(t, r); ck.MaxAge >= 0 && ck.Value != "" {
		t.Errorf("logout cookie: %+v", ck)
	}
	c.Do("GET", "/v1/projects", nil).WantError(401, api.CodeUnauthenticated)
	// Logging out again (stale cookie or none) still succeeds.
	e.Anon().Do("POST", "/v1/auth/logout", nil).Want(204)

	// Expired sessions are rejected and removed.
	c2 := e.Login("alice", apitest.Password)
	_, err := e.App.Store.DB().Exec(`UPDATE web_sessions SET expires_at = ?`, store.FormatTime(domain.Now().Add(-time.Second)))
	e.Must(err)
	r = c2.Do("GET", "/v1/projects", nil).WantError(401, api.CodeUnauthenticated)
	if !r.Contains("expired") {
		t.Errorf("expired: %s", r.Body)
	}
	var n int
	e.Must(e.App.Store.DB().QueryRow(`SELECT count(*) FROM web_sessions`).Scan(&n))
	if n != 0 {
		t.Errorf("expired session not removed: %d", n)
	}
}

func TestSlidingExpiry(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	// Pretend the session was last seen an hour ago and expires soon.
	soon := domain.Now().Add(time.Minute)
	_, err := e.App.Store.DB().Exec(`UPDATE web_sessions SET last_seen_at = ?, expires_at = ?`,
		store.FormatTime(domain.Now().Add(-time.Hour)), store.FormatTime(soon))
	e.Must(err)
	c.Do("GET", "/v1/auth/me", nil).Want(200)
	var exp string
	e.Must(e.App.Store.DB().QueryRow(`SELECT expires_at FROM web_sessions`).Scan(&exp))
	got, _ := store.ParseTime(exp)
	if !got.After(soon.Add(24 * time.Hour)) {
		t.Errorf("expiry not extended: %s", exp)
	}
	// The absolute lifetime caps renewal.
	_, err = e.App.Store.DB().Exec(`UPDATE web_sessions SET created_at = ?, last_seen_at = ?`,
		store.FormatTime(domain.Now().Add(-31*24*time.Hour)), store.FormatTime(domain.Now().Add(-time.Hour)))
	e.Must(err)
	c.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)
}

func TestSecureCookie(t *testing.T) {
	e := apitest.New(t)
	c := e.Anon()
	c.Header.Set("X-Forwarded-Proto", "https")
	r := c.Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).Want(200)
	if !sessionCookie(t, r).Secure {
		t.Error("cookie should be Secure behind an HTTPS proxy")
	}
	e2 := apitest.New(t, func(c *config.Config) { c.Auth.CookieSecure = true })
	r = e2.Anon().Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).Want(200)
	if !sessionCookie(t, r).Secure {
		t.Error("cookie_secure = true should force Secure")
	}
}

func TestChangePassword(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)
	other := e.Login("alice", apitest.Password)

	c.Do("POST", "/v1/auth/password", map[string]string{"old_password": "wrong-one!", "new_password": "a-new-password"}).WantError(403, api.CodeForbidden)
	c.Do("POST", "/v1/auth/password", map[string]string{"old_password": apitest.Password, "new_password": "short"}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", "/v1/auth/password", map[string]string{"old_password": apitest.Password, "new_password": "a-new-password"}).Want(204)

	// The current session survives, other sessions are signed out.
	c.Do("GET", "/v1/auth/me", nil).Want(200)
	other.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)
	e.Anon().Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).WantError(401, api.CodeUnauthenticated)
	e.Login("alice", "a-new-password")

	// Agents cannot change passwords.
	_, key := e.Agent(e.Alice, "a", domain.PermRead, e.Project)
	e.Bearer(key).Do("POST", "/v1/auth/password", map[string]string{"old_password": "a-new-password", "new_password": "agent-chosen-pw"}).WantError(403, api.CodeForbidden)
}
