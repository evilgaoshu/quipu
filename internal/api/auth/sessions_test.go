package auth_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/totp"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClockedEnv(t *testing.T, mutate ...func(*config.Config)) (*apitest.Env, *testClock) {
	t.Helper()
	e := apitest.New(t, mutate...)
	clk := &testClock{t: time.Unix(1_800_000_000, 0).UTC()}
	e.App.Sessions.SetClock(clk.now)
	e.App.MFA.SetClock(clk.now)
	return e, clk
}

func enrolUser2FA(t *testing.T, c *apitest.Client, clk *testClock) ([]byte, []string) {
	t.Helper()
	var setup struct {
		Secret string `json:"secret"`
	}
	c.Do("POST", "/v1/auth/2fa/setup", map[string]string{"password": apitest.Password}).Want(200).JSON(&setup)
	secret, err := totp.DecodeSecret(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	clk.advance(totp.Period * time.Second)
	var rc struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	c.Do("POST", "/v1/auth/2fa/confirm", map[string]string{"code": totp.Code(secret, totp.Step(clk.now()))}).Want(200).JSON(&rc)
	return secret, rc.RecoveryCodes
}

func TestWebSessionsSelfAndAdminEndpoints(t *testing.T) {
	e, clk := newClockedEnv(t, func(cfg *config.Config) {
		cfg.Server.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	})
	bob, _ := e.User("bob")

	// Alice logs in from two devices with forwarded IP and distinct User-Agents.
	a1 := e.Anon()
	a1.Header.Set("X-Forwarded-For", "203.0.113.10")
	a1.Header.Set("User-Agent", "QuipuDesktop/1.0")
	var lr1 auth.LoginResponse
	a1.Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).Want(200).JSON(&lr1)
	a1.CSRF = lr1.CSRFToken

	clk.advance(2 * time.Minute)
	a2 := e.Anon()
	a2.Header.Set("X-Forwarded-For", "198.51.100.77")
	a2.Header.Set("User-Agent", "QuipuMobile/2.0")
	var lr2 auth.LoginResponse
	a2.Do("POST", "/v1/auth/login", map[string]string{"username": "alice", "password": apitest.Password}).Want(200).JSON(&lr2)
	a2.CSRF = lr2.CSRFToken

	// /v1/auth/me exposes session_id and reauth_expires_at for cookie auth.
	var me auth.MeResponse
	a1.Do("GET", "/v1/auth/me", nil).Want(200).JSON(&me)
	if me.SessionID == "" || me.ReauthExpiresAt == nil {
		t.Fatalf("expected session_id and reauth_expires_at in /me: %+v", me)
	}

	// Self list returns both sessions, marks current, never exposes token/csrf.
	r := a1.Do("GET", "/v1/auth/sessions", nil).Want(200)
	if r.Contains("csrf_token") || r.Contains("token_hash") || r.Contains("qs_") {
		t.Fatalf("session list leaked sensitive fields: %s", r.Body)
	}
	var list auth.SessionsResponse
	r.JSON(&list)
	if len(list.Items) != 2 {
		t.Fatalf("want 2 sessions, got %d", len(list.Items))
	}
	var a1ID, a2ID string
	for _, s := range list.Items {
		if s.Current {
			a1ID = s.ID
			if s.IP != "203.0.113.10" || s.UserAgent != "QuipuDesktop/1.0" {
				t.Errorf("a1 metadata mismatch: %+v", s)
			}
		} else {
			a2ID = s.ID
			if s.IP != "198.51.100.77" || s.UserAgent != "QuipuMobile/2.0" {
				t.Errorf("a2 metadata mismatch: %+v", s)
			}
		}
	}
	if a1ID != me.SessionID || a2ID == "" {
		t.Fatalf("a1ID=%q me=%q a2ID=%q", a1ID, me.SessionID, a2ID)
	}

	// Revoking another user's session via self endpoint returns 404.
	b1 := e.Login("bob", apitest.Password)
	b2 := e.Login("bob", apitest.Password)
	var bobMe auth.MeResponse
	b1.Do("GET", "/v1/auth/me", nil).Want(200).JSON(&bobMe)
	a1.Do("DELETE", "/v1/auth/sessions/"+bobMe.SessionID, nil).WantError(404, api.CodeNotFound)

	// Self revoke all other sessions keeps a1 and revokes a2.
	var rev auth.RevokeSessionsResponse
	a1.Do("DELETE", "/v1/auth/sessions", nil).Want(200).JSON(&rev)
	if rev.Revoked != 1 {
		t.Errorf("revoked = %d, want 1", rev.Revoked)
	}
	a2.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)
	a1.Do("GET", "/v1/auth/me", nil).Want(200)

	// Revoking current session via DELETE /v1/auth/sessions/{id} clears cookie and ends session.
	a3 := e.Login("alice", apitest.Password)
	var a3Me auth.MeResponse
	a3.Do("GET", "/v1/auth/me", nil).Want(200).JSON(&a3Me)
	delResp := a3.Do("DELETE", "/v1/auth/sessions/"+a3Me.SessionID, nil).Want(204)
	if ck := sessionCookie(t, delResp); ck.MaxAge >= 0 && ck.Value != "" {
		t.Errorf("expected cleared session cookie, got %+v", ck)
	}
	a3.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)

	// Non-admin cannot access admin user session endpoints (403 forbidden, NOT reauth_required).
	clk.advance(15 * time.Minute)
	b1.Do("GET", "/v1/users/"+e.Alice.UserID+"/sessions", nil).WantError(403, api.CodeForbidden)
	b1.Do("DELETE", "/v1/users/"+e.Alice.UserID+"/sessions", nil).WantError(403, api.CodeForbidden)
	b1.Do("DELETE", "/v1/users/"+e.Alice.UserID+"/sessions/"+a1ID, nil).WantError(403, api.CodeForbidden)

	// Admin with expired step-up gets 403 reauth_required; after reauth can list & revoke Bob's sessions.
	a1.Do("GET", "/v1/users/"+bob.UserID+"/sessions", nil).WantError(403, api.CodeReauthRequired)
	a1.Do("POST", "/v1/auth/reauth", map[string]string{"password": apitest.Password}).Want(200)
	var bobSessions auth.SessionsResponse
	a1.Do("GET", "/v1/users/"+bob.UserID+"/sessions", nil).Want(200).JSON(&bobSessions)
	if len(bobSessions.Items) != 2 {
		t.Fatalf("bob sessions = %d, want 2", len(bobSessions.Items))
	}
	// Admin revokes one of Bob's sessions.
	a1.Do("DELETE", "/v1/users/"+bob.UserID+"/sessions/"+bobMe.SessionID, nil).Want(204)
	b1.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)
	b2.Do("GET", "/v1/auth/me", nil).Want(200)
	// Admin revokes all remaining sessions of Bob.
	a1.Do("DELETE", "/v1/users/"+bob.UserID+"/sessions", nil).Want(200).JSON(&rev)
	if rev.Revoked != 1 {
		t.Errorf("admin revoke all = %d, want 1", rev.Revoked)
	}
	b2.Do("GET", "/v1/auth/me", nil).WantError(401, api.CodeUnauthenticated)

	// Agents cannot call session endpoints or reauth (403 forbidden).
	_, key := e.Agent(e.Alice, "bot", domain.PermAll, e.Project)
	ag := e.Bearer(key)
	ag.Do("GET", "/v1/auth/sessions", nil).WantError(403, api.CodeForbidden)
	ag.Do("DELETE", "/v1/auth/sessions", nil).WantError(403, api.CodeForbidden)
	ag.Do("DELETE", "/v1/auth/sessions/"+a1ID, nil).WantError(403, api.CodeForbidden)
	ag.Do("POST", "/v1/auth/reauth", map[string]string{"password": apitest.Password}).WantError(403, api.CodeForbidden)
}

func TestReauthEndpointHardeningAnd2FA(t *testing.T) {
	e, clk := newClockedEnv(t)
	alice := e.Login("alice", apitest.Password)

	// Cross-site request to /v1/auth/reauth is rejected.
	alice.Header.Set("Origin", "https://evil.example")
	alice.Do("POST", "/v1/auth/reauth", map[string]string{"password": apitest.Password}).WantError(403, api.CodeCSRF)
	alice.Header.Del("Origin")

	// Expire step-up window -> /v1/auth/me omits reauth_expires_at; sensitive call returns 403 reauth_required with methods=["password"].
	clk.advance(11 * time.Minute)
	var me auth.MeResponse
	alice.Do("GET", "/v1/auth/me", nil).Want(200).JSON(&me)
	if me.ReauthExpiresAt != nil {
		t.Errorf("expected nil reauth_expires_at after expiry, got %v", me.ReauthExpiresAt)
	}
	r := alice.Do("GET", "/v1/settings/providers", nil).WantError(403, api.CodeReauthRequired)
	var eb api.ErrorBody
	r.JSON(&eb)
	if strings.Join(eb.Error.Methods, ",") != "password" {
		t.Errorf("methods = %v, want [password]", eb.Error.Methods)
	}

	// Wrong password returns 400 field="password" (not 401); repeated failures hit 429 rate_limited.
	for i := 0; i < 5; i++ {
		bad := alice.Do("POST", "/v1/auth/reauth", map[string]string{"password": "wrong-password"}).WantError(400, api.CodeInvalidArgument)
		var b api.ErrorBody
		bad.JSON(&b)
		if b.Error.Field != "password" {
			t.Fatalf("expected field=password, got %+v", b.Error)
		}
	}
	limited := alice.Do("POST", "/v1/auth/reauth", map[string]string{"password": apitest.Password}).WantError(429, api.CodeRateLimited)
	if limited.Header.Get("Retry-After") == "" {
		t.Error("expected Retry-After header on 429")
	}

	// Fresh user with 2FA enabled gets methods=["totp","recovery_code"] and must verify with TOTP/recovery code.
	bob, _ := e.User("bob")
	_ = bob
	bobClient := e.Login("bob", apitest.Password)
	sec, codes := enrolUser2FA(t, bobClient, clk)
	clk.advance(11 * time.Minute)
	r = bobClient.Do("GET", "/v1/export", nil).WantError(403, api.CodeReauthRequired)
	r.JSON(&eb)
	if strings.Join(eb.Error.Methods, ",") != "totp,recovery_code" {
		t.Errorf("2FA methods = %v, want [totp recovery_code]", eb.Error.Methods)
	}
	// Cannot downgrade to password.
	bobClient.Do("POST", "/v1/auth/reauth", map[string]string{"password": apitest.Password}).WantError(400, api.CodeInvalidArgument)
	// Valid TOTP unlocks /v1/export.
	clk.advance(totp.Period * time.Second)
	var rr service.ReauthResult
	bobClient.Do("POST", "/v1/auth/reauth", map[string]string{"code": totp.Code(sec, totp.Step(clk.now()))}).Want(200).JSON(&rr)
	if rr.Method != "totp" {
		t.Errorf("reauth method = %q", rr.Method)
	}
	bobClient.Do("GET", "/v1/export", nil).Want(200)

	// Recovery code also works after window expires again.
	clk.advance(11 * time.Minute)
	bobClient.Do("GET", "/v1/export", nil).WantError(403, api.CodeReauthRequired)
	bobClient.Do("POST", "/v1/auth/reauth", map[string]string{"code": codes[0]}).Want(200).JSON(&rr)
	if rr.Method != "recovery_code" {
		t.Errorf("reauth method = %q, want recovery_code", rr.Method)
	}
	bobClient.Do("GET", "/v1/export", nil).Want(200)
}

// TestStepUpAllSensitiveRoutesAndAuthzOrder audits EVERY step-up gated route:
//  1. Unauthorized Web users get 403 forbidden / 404 not_found (NEVER reauth_required).
//  2. Agents get 403 forbidden (unaffected by step-up).
//  3. Authorized Web users with expired step-up get 403 reauth_required.
//  4. After POST /v1/auth/reauth, authorized Web users succeed.
func TestStepUpAllSensitiveRoutesAndAuthzOrder(t *testing.T) {
	e, clk := newClockedEnv(t)
	bob, _ := e.User("bob")
	carol, _ := e.User("carol")
	alice := e.Login("alice", apitest.Password)
	bobClient := e.Login("bob", apitest.Password)
	carolClient := e.Login("carol", apitest.Password)

	// Setup resources while sessions are fresh: agent, team, team member, invite, agent API key.
	aliceAgentID, aliceKey := e.Agent(e.Alice, "alice-agent", domain.PermAll, e.Project)
	agentClient := e.Bearer(aliceKey)

	var team struct {
		ID string `json:"id"`
	}
	alice.Do("POST", "/v1/teams", map[string]string{"name": "core"}).Want(201).JSON(&team)
	alice.Do("POST", "/v1/teams/"+team.ID+"/members", map[string]string{"user": "bob", "role": "viewer"}).Want(201)
	alice.Do("POST", "/v1/teams/"+team.ID+"/members", map[string]string{"user": "carol", "role": "member"}).Want(201)
	_, _ = e.User("erin")
	var inv struct {
		ID string `json:"id"`
	}
	alice.Do("POST", "/v1/teams/"+team.ID+"/invites", map[string]any{"role": "member"}).Want(201).JSON(&inv)

	// Expire all step-up windows.
	clk.advance(15 * time.Minute)

	// Non-gated endpoints still work with expired step-up (including agents).
	alice.Do("GET", "/v1/projects", nil).Want(200)
	alice.Do("GET", "/v1/users", nil).Want(200)
	alice.Do("GET", "/v1/teams/"+team.ID+"/invites", nil).Want(200)
	alice.Do("GET", "/v1/auth/sessions", nil).Want(200)
	agentClient.Do("GET", "/v1/projects", nil).Want(200)

	type routeCase struct {
		name         string
		method       string
		path         string
		body         any
		unauthClient *apitest.Client
		unauthStatus int
		unauthCode   string
		wantOK       int // expected status after reauth (0 = any non-reauth_required 2xx/4xx)
	}

	cases := []routeCase{
		// (a) Provider settings
		{"get providers", "GET", "/v1/settings/providers", nil, bobClient, 403, api.CodeForbidden, 200},
		{"put providers", "PUT", "/v1/settings/providers", map[string]any{"llm": map[string]any{"provider": "none"}}, bobClient, 403, api.CodeForbidden, 200},
		{"test providers", "POST", "/v1/settings/providers/test", map[string]string{"kind": "llm"}, bobClient, 403, api.CodeForbidden, 200},
		// (b) User & role management
		{"create user", "POST", "/v1/users", map[string]any{"username": "dave"}, bobClient, 403, api.CodeForbidden, 201},
		{"patch other user", "PATCH", "/v1/users/" + bob.UserID, map[string]any{"display_name": "Robert"}, carolClient, 404, api.CodeNotFound, 200},
		{"patch self is_admin forbidden", "PATCH", "/v1/users/" + bob.UserID, map[string]any{"is_admin": true}, bobClient, 403, api.CodeForbidden, 200},
		{"admin set password", "POST", "/v1/users/" + bob.UserID + "/password", map[string]any{"password": "new-temp-pass-9"}, bobClient, 403, api.CodeForbidden, 204},
		{"add team member", "POST", "/v1/teams/" + team.ID + "/members", map[string]string{"user": "erin", "role": "member"}, bobClient, 403, api.CodeForbidden, 201},
		{"set member role", "PATCH", "/v1/teams/" + team.ID + "/members/" + carol.UserID, map[string]string{"role": "admin"}, bobClient, 403, api.CodeForbidden, 200},
		{"remove team member", "DELETE", "/v1/teams/" + team.ID + "/members/" + carol.UserID, nil, bobClient, 403, api.CodeForbidden, 204},
		// (c) Others' 2FA, security settings & user sessions
		{"reset user 2fa", "DELETE", "/v1/users/" + bob.UserID + "/2fa", nil, bobClient, 403, api.CodeForbidden, 204},
		{"get security settings", "GET", "/v1/settings/security", nil, bobClient, 403, api.CodeForbidden, 200},
		{"put security settings", "PUT", "/v1/settings/security", map[string]bool{"require_2fa": false}, bobClient, 403, api.CodeForbidden, 200},
		{"list user sessions", "GET", "/v1/users/" + bob.UserID + "/sessions", nil, bobClient, 403, api.CodeForbidden, 200},
		{"revoke all user sessions", "DELETE", "/v1/users/" + bob.UserID + "/sessions", nil, bobClient, 403, api.CodeForbidden, 200},
		{"revoke one user session", "DELETE", "/v1/users/" + bob.UserID + "/sessions/missing", nil, bobClient, 403, api.CodeForbidden, 404},
		// (d) Export
		{"export", "GET", "/v1/export", nil, nil, 0, "", 200},
		// (e) Creating agent API keys
		{"create agent key", "POST", "/v1/agents/" + aliceAgentID + "/keys", map[string]string{"name": "ci"}, bobClient, 404, api.CodeNotFound, 201},
		// (f) OAuth authorization management
		{"list oauth grants", "GET", "/v1/agents/" + aliceAgentID + "/oauth-grants", nil, bobClient, 404, api.CodeNotFound, 200},
		{"revoke oauth grant", "DELETE", "/v1/agents/" + aliceAgentID + "/oauth-grants/missing", nil, bobClient, 404, api.CodeNotFound, 404},
		// (g) Team invitations
		{"create invite", "POST", "/v1/teams/" + team.ID + "/invites", map[string]any{"role": "viewer"}, bobClient, 403, api.CodeForbidden, 201},
		{"revoke invite", "DELETE", "/v1/teams/" + team.ID + "/invites/" + inv.ID, nil, bobClient, 403, api.CodeForbidden, 204},
	}

	// Phase 1: check unauthorized Web users (before reauth), agents, and expired authorized Web user.
	for _, tc := range cases {
		t.Run("blocked/"+tc.name, func(t *testing.T) {
			if tc.unauthClient != nil {
				tc.unauthClient.Do(tc.method, tc.path, tc.body).WantError(tc.unauthStatus, tc.unauthCode)
			}
			// Agents ALWAYS receive 403 forbidden (never reauth_required).
			agentClient.Do(tc.method, tc.path, tc.body).WantError(403, api.CodeForbidden)
			// Authorized admin Alice with expired step-up receives 403 reauth_required.
			// (Skip the "patch self is_admin" case for Alice since Alice is admin modifying Bob, which is tested by "patch other user".)
			if tc.name != "patch self is_admin forbidden" {
				alice.Do(tc.method, tc.path, tc.body).WantError(403, api.CodeReauthRequired)
			}
		})
	}

	// Phase 2: Alice re-authenticates once -> EVERY gated route succeeds!
	alice.Do("POST", "/v1/auth/reauth", map[string]string{"password": apitest.Password}).Want(200)
	for _, tc := range cases {
		if tc.name == "patch self is_admin forbidden" {
			continue
		}
		t.Run("allowed/"+tc.name, func(t *testing.T) {
			resp := alice.Do(tc.method, tc.path, tc.body)
			if resp.Status != tc.wantOK {
				var eb api.ErrorBody
				_ = json.Unmarshal(resp.Body, &eb)
				t.Fatalf("%s %s: status %d (want %d), body=%s", tc.method, tc.path, resp.Status, tc.wantOK, resp.Body)
			}
		})
	}
}
