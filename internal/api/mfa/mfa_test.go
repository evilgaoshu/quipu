package mfa_test

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	authapi "github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/api/mfa"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/totp"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) next() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(totp.Period * time.Second)
	return totp.Step(c.t)
}

func fixture(t *testing.T) (*apitest.Env, *clock) {
	e := apitest.New(t)
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	e.App.MFA.SetClock(c.now)
	return e, c
}

// enrol turns on 2FA for the client's user and returns the secret.
func enrol(t *testing.T, c *apitest.Client, clk *clock) ([]byte, []string) {
	t.Helper()
	var setup struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
	}
	c.Do("POST", "/v1/auth/2fa/setup", map[string]string{"password": "wrong-password"}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", "/v1/auth/2fa/setup", map[string]string{"password": apitest.Password}).Want(200).JSON(&setup)
	if !strings.HasPrefix(setup.URI, "otpauth://totp/Quipu") || !strings.Contains(setup.URI, "secret="+setup.Secret) {
		t.Fatalf("setup = %+v", setup)
	}
	secret, err := totp.DecodeSecret(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	var rc mfa.RecoveryCodesResponse
	c.Do("POST", "/v1/auth/2fa/confirm", map[string]string{"code": totp.Code(secret, clk.next())}).Want(200).JSON(&rc)
	if len(rc.RecoveryCodes) != 10 {
		t.Fatalf("recovery codes = %v", rc)
	}
	return secret, rc.RecoveryCodes
}

func rawPost(t *testing.T, e *apitest.Env, path, ctype, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", e.Server.URL+path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// #39: login CSRF.
func TestLoginCSRF(t *testing.T) {
	e := apitest.New(t)
	body := `{"username":"alice","password":"` + apitest.Password + `"}`
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
		if r := rawPost(t, e, "/v1/auth/login", ct, body, nil); r.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q: %d", ct, r.StatusCode)
		}
	}
	for _, h := range []map[string]string{
		{"Origin": "https://evil.example"},
		{"Origin": "null"},
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
	} {
		if r := rawPost(t, e, "/v1/auth/login", "application/json", body, h); r.StatusCode != http.StatusForbidden {
			t.Errorf("%v: %d", h, r.StatusCode)
		}
		if r := rawPost(t, e, "/v1/auth/login/2fa", "application/json", `{"mfa_token":"x","code":"1"}`, h); r.StatusCode != http.StatusForbidden {
			t.Errorf("2fa %v: %d", h, r.StatusCode)
		}
	}
	same := map[string]string{"Origin": e.Server.URL, "Sec-Fetch-Site": "same-origin"}
	if r := rawPost(t, e, "/v1/auth/login", "application/json; charset=utf-8", body, same); r.StatusCode != 200 {
		t.Errorf("same-origin login: %d", r.StatusCode)
	}
}

func TestTwoFactorLogin(t *testing.T) {
	e, clk := fixture(t)
	alice := e.Login("alice", apitest.Password)
	var st struct {
		Enabled  bool `json:"enabled"`
		Required bool `json:"required"`
	}
	alice.Do("GET", "/v1/auth/2fa", nil).Want(200).JSON(&st)
	if st.Enabled || st.Required {
		t.Fatalf("status = %+v", st)
	}
	secret, codes := enrol(t, alice, clk)

	// Password login now answers 202 with a challenge and no cookie.
	anon := e.Anon()
	r := anon.Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).Want(http.StatusAccepted)
	var ch authapi.LoginChallenge
	r.JSON(&ch)
	if !ch.MFARequired || ch.MFAToken == "" || r.Header.Get("Set-Cookie") != "" {
		t.Fatalf("challenge = %+v %v", ch, r.Header)
	}
	anon.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)
	anon.Do("POST", "/v1/auth/login/2fa", map[string]string{"mfa_token": ch.MFAToken, "code": "000000"}).WantError(401, api.CodeUnauthenticated)
	var lr authapi.LoginResponse
	anon.Do("POST", "/v1/auth/login/2fa", map[string]string{"mfa_token": ch.MFAToken, "code": totp.Code(secret, clk.next())}).Want(200).JSON(&lr)
	if lr.CSRFToken == "" || lr.User == nil || !lr.User.TOTPEnabled {
		t.Fatalf("login response = %+v", lr)
	}
	anon.Do("GET", "/v1/auth/me", nil).Want(200)
	anon.Do("POST", "/v1/auth/login/2fa", map[string]string{"mfa_token": ch.MFAToken, "code": codes[0]}).
		WantError(401, mfa.CodeMFAChallengeExpired)

	// A recovery code works once.
	c2 := e.Anon()
	c2.Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).Want(202).JSON(&ch)
	c2.Do("POST", "/v1/auth/login/2fa", map[string]string{"mfa_token": ch.MFAToken, "code": codes[0]}).Want(200)

	// Agents (API keys) are not affected.
	_, key := e.Agent(e.Alice, "bot", domain.PermRead, e.Project)
	e.Bearer(key).Do("GET", "/v1/projects", nil).Want(200)
	e.Bearer(key).Do("GET", "/v1/auth/2fa", nil).WantError(403, api.CodeForbidden)
}

func TestForcedPasswordChangeAndRequired2FA(t *testing.T) {
	e, clk := fixture(t)
	alice := e.Login("alice", apitest.Password)
	var bob domain.User
	alice.Do("POST", "/v1/users", map[string]any{"username": "bob", "password": "password123"}).WantError(400, api.CodeInvalidArgument)
	alice.Do("POST", "/v1/users", map[string]any{"username": "bob", "password": "bob" + "bob" + "bob"}).Want(201).JSON(&bob)
	if !bob.MustChangePassword {
		t.Fatal("new user must change the password")
	}

	// Bob's session is restricted to changing the password.
	c := e.Anon()
	var lr authapi.LoginResponse
	c.Do("POST", "/v1/auth/login", map[string]string{"username": "bob", "password": "bobbobbob"}).Want(200).JSON(&lr)
	if len(lr.RequiredActions) != 1 || lr.RequiredActions[0] != "change_password" {
		t.Fatalf("required actions = %v", lr.RequiredActions)
	}
	c.CSRF = lr.CSRFToken
	c.Do("GET", "/v1/projects", nil).WantError(403, authapi.CodePasswordChangeRequired)
	var me authapi.MeResponse
	c.Do("GET", "/v1/auth/me", nil).Want(200).JSON(&me)
	if len(me.RequiredActions) != 1 {
		t.Errorf("me = %+v", me)
	}
	c.Do("POST", "/v1/auth/password", map[string]string{"old_password": "bobbobbob", "new_password": "bob"}).WantError(400, api.CodeInvalidArgument)
	c.Do("POST", "/v1/auth/password", map[string]string{"old_password": "bobbobbob", "new_password": "bobs-own-secret"}).Want(204)
	c.Do("GET", "/v1/projects", nil).Want(200)

	// Requiring 2FA: the admin needs it first.
	alice.Do("PUT", "/v1/settings/security", map[string]bool{"require_2fa": true}).WantError(409, api.CodeConflict)
	enrol(t, alice, clk)
	alice.Do("PUT", "/v1/settings/security", map[string]any{}).WantError(400, api.CodeInvalidArgument)
	alice.Do("PUT", "/v1/settings/security", map[string]bool{"require_2fa": true}).Want(200)
	c.Do("GET", "/v1/settings/security", nil).WantError(403, authapi.CodeMFAEnrollmentRequired)
	c.Do("GET", "/v1/projects", nil).WantError(403, authapi.CodeMFAEnrollmentRequired)
	c.Do("GET", "/v1/auth/2fa", nil).Want(200)

	// Bob enrols; the restriction ends.
	var setup struct {
		Secret string `json:"secret"`
	}
	c.Do("POST", "/v1/auth/2fa/setup", map[string]string{"password": "bobs-own-secret"}).Want(200).JSON(&setup)
	sec, _ := totp.DecodeSecret(setup.Secret)
	c.Do("POST", "/v1/auth/2fa/confirm", map[string]string{"code": totp.Code(sec, clk.next())}).Want(200)
	c.Do("GET", "/v1/projects", nil).Want(200)
	c.Do("POST", "/v1/auth/2fa/disable", map[string]string{"password": "bobs-own-secret", "code": totp.Code(sec, clk.next())}).
		WantError(409, api.CodeConflict)

	// Lost device: another admin resets it; bob's existing sessions are revoked and bob must enrol again at next sign-in.
	c.Do("DELETE", "/v1/users/"+e.Alice.UserID+"/2fa", nil).WantError(403, api.CodeForbidden)
	alice.Do("DELETE", "/v1/users/"+e.Alice.UserID+"/2fa", nil).WantError(409, api.CodeConflict)
	alice.Do("DELETE", "/v1/users/"+bob.ID+"/2fa", nil).Want(204)
	c.Do("GET", "/v1/projects", nil).WantError(401, api.CodeUnauthenticated)
	bFresh := e.Anon()
	bFresh.Do("POST", "/v1/auth/login", map[string]string{"username": "bob", "password": "bobs-own-secret"}).Want(200).JSON(&lr)
	if len(lr.RequiredActions) != 1 || lr.RequiredActions[0] != "enroll_2fa" {
		t.Errorf("after 2fa reset login required_actions = %v", lr.RequiredActions)
	}
	bFresh.Do("GET", "/v1/projects", nil).WantError(403, authapi.CodeMFAEnrollmentRequired)
	var list struct{ Items []domain.User }
	alice.Do("GET", "/v1/users", nil).Want(200).JSON(&list)
	for _, u := range list.Items {
		if u.Username == "bob" && u.TOTPEnabled {
			t.Error("bob still has 2FA")
		}
		if u.Username == "alice" && !u.TOTPEnabled {
			t.Error("alice lost 2FA")
		}
	}

	// Admin password reset is temporary by default.
	alice.Do("POST", "/v1/users/"+bob.ID+"/password", map[string]string{"password": "temporary-pass-9"}).Want(204)
	b2 := e.Anon()
	b2.Do("POST", "/v1/auth/login", map[string]string{"username": "bob", "password": "temporary-pass-9"}).Want(200).JSON(&lr)
	if len(lr.RequiredActions) != 2 || lr.RequiredActions[0] != "change_password" {
		t.Errorf("after admin reset: %v", lr.RequiredActions)
	}
}
