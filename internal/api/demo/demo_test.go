package demo_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/demo"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/oauth"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

func TestDemoStatusEndpoint(t *testing.T) {
	t.Run("disabled hides credentials and banner", func(t *testing.T) {
		env := apitest.New(t, func(cfg *config.Config) {
			cfg.Demo.Enabled = false
			cfg.Demo.Username = "demo"
			cfg.Demo.Password = "quipu-demo"
		})
		r := env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK)
		if cc := r.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", cc)
		}
		var got demo.StatusResponse
		r.JSON(&got)
		if got.Enabled || got.Banner != nil || got.Credentials != nil {
			t.Fatalf("unexpected disabled response: %+v (raw: %s)", got, r.Body)
		}
		if r.Contains("quipu-demo") || r.Contains("banner") {
			t.Fatalf("disabled response leaked fields: %s", r.Body)
		}
	})

	t.Run("enabled default banner without credentials", func(t *testing.T) {
		env := apitest.New(t, func(cfg *config.Config) {
			cfg.Demo.Enabled = true
		})
		r := env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK)
		var got demo.StatusResponse
		r.JSON(&got)
		if !got.Enabled {
			t.Fatal("expected enabled=true")
		}
		if got.Banner == nil || got.Banner.EN != config.DefaultDemoBannerEN || got.Banner.ZH != config.DefaultDemoBannerZH {
			t.Fatalf("unexpected default banner: %+v", got.Banner)
		}
		if got.Credentials != nil {
			t.Fatalf("expected credentials omitted when username empty, got %+v", got.Credentials)
		}
	})

	t.Run("enabled custom banner and credentials", func(t *testing.T) {
		env := apitest.New(t, func(cfg *config.Config) {
			cfg.Demo.Enabled = true
			cfg.Demo.BannerEN = "Custom EN demo notice"
			cfg.Demo.BannerZH = "自定义中文演示提示"
			cfg.Demo.Username = "demo"
			cfg.Demo.Password = "quipu-demo"
		})
		r := env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK)
		var got demo.StatusResponse
		r.JSON(&got)
		if !got.Enabled || got.Banner == nil || got.Credentials == nil {
			t.Fatalf("unexpected response: %+v", got)
		}
		if got.Banner.EN != "Custom EN demo notice" || got.Banner.ZH != "自定义中文演示提示" {
			t.Errorf("banner = %+v", got.Banner)
		}
		if got.Credentials.Username != "demo" || got.Credentials.Password != "quipu-demo" {
			t.Errorf("credentials = %+v", got.Credentials)
		}
	})
}

func TestDemoModeEnforcement(t *testing.T) {
	// Seed data before toggling demo mode on (mirrors production demo seeding),
	// then verify every prohibited endpoint is rejected with 403 demo_restricted
	// (or 403 access_denied for OAuth dynamic registration).
	env := apitest.New(t)
	demoUser, demoProj := env.User("demo")
	team, err := env.App.Teams.Create(env.Ctx, env.Alice, service.CreateTeamInput{Name: "demo-team"})
	env.Must(err)
	_, err = env.App.Teams.AddMember(env.Ctx, env.Alice, team.Team.ID, demoUser.Username, domain.RoleAdmin)
	env.Must(err)
	inv, err := env.App.Teams.CreateInvite(env.Ctx, env.Alice, team.Team.ID, service.CreateInviteInput{Role: domain.RoleMember})
	env.Must(err)

	ag, err := env.App.Agents.Create(env.Ctx, demoUser, service.CreateAgentInput{Name: "demo-agent", Harness: "test"})
	env.Must(err)
	k, kPlain, err := env.App.Agents.CreateKey(env.Ctx, demoUser, ag.ID, service.CreateKeyInput{Name: "seeded"})
	env.Must(err)

	// Enable demo mode on the running config.
	env.App.Config.Demo.Enabled = true

	demoClient := env.Login("demo", apitest.Password)
	adminClient := env.Login("alice", apitest.Password)
	agentClient := env.Bearer(kPlain)
	anon := env.Anon()

	// Auth boundary: unauthenticated requests to protected endpoints still get 401.
	anon.Do("POST", "/v1/auth/password", map[string]string{"old_password": "a", "new_password": "new-password-123"}).
		WantError(http.StatusUnauthorized, api.CodeUnauthenticated)
	anon.Do("GET", "/v1/export", nil).
		WantError(http.StatusUnauthorized, api.CodeUnauthenticated)

	// Prohibited authenticated endpoints for non-admin demo user AND admin user.
	restricted := []struct {
		name   string
		client *apitest.Client
		method string
		path   string
		body   any
	}{
		{"demo change password", demoClient, "POST", "/v1/auth/password", map[string]string{"old_password": apitest.Password, "new_password": "brand-new-password-99"}},
		{"admin change password", adminClient, "POST", "/v1/auth/password", map[string]string{"old_password": apitest.Password, "new_password": "brand-new-password-99"}},
		{"admin force set user password", adminClient, "POST", "/v1/users/" + demoUser.UserID + "/password", map[string]any{"password": "brand-new-password-99"}},
		{"demo force set user password", demoClient, "POST", "/v1/users/" + demoUser.UserID + "/password", map[string]any{"password": "brand-new-password-99"}},
		{"demo 2fa setup", demoClient, "POST", "/v1/auth/2fa/setup", map[string]string{"password": apitest.Password}},
		{"demo 2fa confirm", demoClient, "POST", "/v1/auth/2fa/confirm", map[string]string{"code": "123456"}},
		{"demo 2fa disable", demoClient, "POST", "/v1/auth/2fa/disable", map[string]string{"password": apitest.Password, "code": "123456"}},
		{"demo 2fa recovery codes", demoClient, "POST", "/v1/auth/2fa/recovery-codes", map[string]string{"password": apitest.Password, "code": "123456"}},
		{"admin reset user 2fa", adminClient, "DELETE", "/v1/users/" + demoUser.UserID + "/2fa", nil},
		{"demo create agent api key", demoClient, "POST", "/v1/agents/" + ag.ID + "/keys", map[string]string{"name": "blocked"}},
		{"demo revoke agent api key", demoClient, "DELETE", "/v1/agents/" + ag.ID + "/keys/" + k.ID, nil},
		{"agent oauth agent key", agentClient, "POST", "/oauth/agent-key", map[string]string{"name": "blocked"}},
		{"demo put provider settings", demoClient, "PUT", "/v1/settings/providers", map[string]any{"llm": map[string]any{"provider": "openai", "model": "gpt-4.1-mini"}}},
		{"admin put provider settings", adminClient, "PUT", "/v1/settings/providers", map[string]any{"llm": map[string]any{"provider": "openai", "model": "gpt-4.1-mini"}}},
		{"admin test provider settings", adminClient, "POST", "/v1/settings/providers/test", map[string]string{"kind": "llm"}},
		{"demo put security settings", demoClient, "PUT", "/v1/settings/security", map[string]bool{"require_2fa": true}},
		{"admin put security settings", adminClient, "PUT", "/v1/settings/security", map[string]bool{"require_2fa": true}},
		{"admin rebuild index", adminClient, "POST", "/v1/index/rebuild", map[string]bool{"force": true}},
		{"demo export", demoClient, "GET", "/v1/export", nil},
		{"admin export", adminClient, "GET", "/v1/export?format=markdown", nil},
		{"demo create invite", demoClient, "POST", "/v1/teams/" + team.Team.ID + "/invites", map[string]any{"role": "member"}},
		{"admin create invite", adminClient, "POST", "/v1/teams/" + team.Team.ID + "/invites", map[string]any{"role": "member"}},
		{"admin revoke invite", adminClient, "DELETE", "/v1/teams/" + team.Team.ID + "/invites/" + inv.ID, nil},
		{"public preview invite", anon, "GET", "/v1/invites/" + inv.Code, nil},
		{"demo accept invite", demoClient, "POST", "/v1/invites/accept", map[string]string{"code": inv.Code}},
		{"public invite signup", anon, "POST", "/v1/invites/signup", map[string]string{"code": inv.Code, "username": "evil", "password": "evil-password-123"}},
		{"admin create user", adminClient, "POST", "/v1/users", map[string]string{"username": "newuser", "password": "new-password-123"}},
	}

	for _, tc := range restricted {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.client.Do(tc.method, tc.path, tc.body).WantError(http.StatusForbidden, api.CodeDemoRestricted)
			if !strings.Contains(string(r.Body), "demo mode") {
				t.Errorf("error message should mention demo mode: %s", r.Body)
			}
		})
	}

	// OAuth dynamic client registration returns 403 access_denied and metadata
	// omits registration_endpoint.
	t.Run("oauth dynamic client registration blocked", func(t *testing.T) {
		r := anon.Do("POST", "/oauth/register", map[string]any{
			"client_name":   "demo-test",
			"redirect_uris": []string{"http://127.0.0.1:8080/callback"},
		}).Want(http.StatusForbidden)
		var oe oauth.Error
		r.JSON(&oe)
		if oe.Code != "access_denied" || !strings.Contains(oe.Description, "demo mode") {
			t.Fatalf("unexpected oauth error: %+v", oe)
		}

		// Even without a JSON body, demo mode rejects immediately with 403.
		anon.Do("POST", "/oauth/register", nil).Want(http.StatusForbidden)

		// Server metadata omits registration_endpoint.
		metaResp := anon.Do("GET", "/.well-known/oauth-authorization-server", nil).Want(http.StatusOK)
		var meta oauth.ServerMetadata
		metaResp.JSON(&meta)
		if meta.RegistrationEndpoint != "" {
			t.Fatalf("registration_endpoint should be omitted in demo mode, got %q", meta.RegistrationEndpoint)
		}
	})

	// Sanity check: FTS5-only keyword search works cleanly in demo mode with no
	// LLM or embedding provider configured.
	t.Run("fts5 keyword search works without providers", func(t *testing.T) {
		if env.App.Config.LLM.Enabled() || env.App.Config.Embedding.Enabled() {
			t.Fatal("expected no providers configured")
		}
		demoClient.Do("POST", "/v1/projects/"+demoProj.ID+"/memories", map[string]any{
			"content": "Aurora payments uses idempotency keys on every charge request and retries with exponential backoff.",
			"kind":    "decision",
			"mode":    "auto",
		}).Want(http.StatusCreated)
		demoClient.Do("POST", "/v1/projects/"+demoProj.ID+"/memories", map[string]any{
			"content": "支付回调必须校验签名并使用幂等键去重。",
			"kind":    "procedure",
			"mode":    "auto",
		}).Want(http.StatusCreated)

		for _, q := range []string{"idempotency backoff", "幂等键"} {
			r := demoClient.Do("POST", "/v1/search", map[string]any{
				"query":       q,
				"project_ids": []string{demoProj.ID},
			}).Want(http.StatusOK)
			var res search.Result
			r.JSON(&res)
			if res.Mode != search.ModeKeyword {
				t.Errorf("query %q: mode = %q, want %q", q, res.Mode, search.ModeKeyword)
			}
			if res.Notice != "" {
				t.Errorf("query %q: unexpected notice %q", q, res.Notice)
			}
			if len(res.Items) == 0 {
				t.Errorf("query %q: expected at least 1 FTS5 hit", q)
			}
		}
	})
}

func TestDemoSharedAccountProtections(t *testing.T) {
	env := apitest.New(t)
	env.User("demo")
	env.App.Config.Demo.Enabled = true
	env.App.Config.Demo.Username = "demo"
	env.App.Config.Demo.Password = apitest.Password

	sessionID := func(c *apitest.Client) string {
		var me struct {
			SessionID string `json:"session_id"`
		}
		c.Do("GET", "/v1/auth/me", nil).Want(http.StatusOK).JSON(&me)
		if me.SessionID == "" {
			t.Fatal("no session_id")
		}
		return me.SessionID
	}

	visitorA := env.Login("demo", apitest.Password)
	visitorB := env.Login("demo", apitest.Password)
	idA, idB := sessionID(visitorA), sessionID(visitorB)

	// Other visitors' address and browser are not revealed: session list.
	visitorA.Header.Set("User-Agent", "visitor-a-browser")
	var list struct {
		Items []map[string]any `json:"items"`
	}
	r := visitorA.Do("GET", "/v1/auth/sessions", nil).Want(http.StatusOK)
	r.JSON(&list)
	if len(list.Items) < 2 {
		t.Fatalf("expected >= 2 sessions, got %s", r.Body)
	}
	for _, it := range list.Items {
		if it["ip"] != "" || it["user_agent"] != "" {
			t.Errorf("session leaks client info: %v", it)
		}
	}
	// ... nor in the audit log.
	r = visitorA.Do("GET", "/v1/audit?limit=200", nil).Want(http.StatusOK)
	var audit struct {
		Items []struct {
			Action string         `json:"action"`
			Meta   map[string]any `json:"meta"`
		} `json:"items"`
	}
	r.JSON(&audit)
	if len(audit.Items) == 0 {
		t.Fatal("expected audit entries for the demo user")
	}
	for _, e := range audit.Items {
		for _, k := range []string{"ip", "user_agent", "forwarded_for"} {
			if _, ok := e.Meta[k]; ok {
				t.Errorf("audit %s leaks meta.%s: %v", e.Action, k, e.Meta)
			}
		}
	}
	// The operator (admin) still sees them.
	r = env.Login("alice", apitest.Password).Do("GET", "/v1/audit?action=auth.login&limit=200", nil).Want(http.StatusOK)
	if !r.Contains(`"ip"`) {
		t.Errorf("admin audit should keep meta.ip: %s", r.Body)
	}

	// Profile edits and imports are refused.
	demoUser, err := env.App.Users.Get(env.Ctx, mustUserID(t, visitorA))
	env.Must(err)
	visitorA.Do("PATCH", "/v1/users/"+demoUser.ID, map[string]string{"display_name": "defaced"}).
		WantError(http.StatusForbidden, api.CodeDemoRestricted)
	visitorA.Do("POST", "/v1/import?format=quipu-jsonl", "{}\n").
		WantError(http.StatusForbidden, api.CodeDemoRestricted)

	// One visitor cannot sign out the others on the shared account.
	visitorA.Do("DELETE", "/v1/auth/sessions", nil).WantError(http.StatusForbidden, api.CodeDemoRestricted)
	visitorA.Do("DELETE", "/v1/auth/sessions/"+idB, nil).WantError(http.StatusForbidden, api.CodeDemoRestricted)
	visitorB.Do("GET", "/v1/auth/me", nil).Want(http.StatusOK)

	// Signing out the current session is still allowed.
	visitorA.Do("DELETE", "/v1/auth/sessions/"+idA, nil).Want(http.StatusNoContent)
	visitorA.Do("GET", "/v1/auth/me", nil).Want(http.StatusUnauthorized)
	visitorB.Do("GET", "/v1/auth/me", nil).Want(http.StatusOK)

	// Failed logins against the shared account do not lock it for everyone:
	// the per-username limit (burst 10) is skipped, the per-IP limit stays.
	anon := env.Anon()
	for i := 0; i < 12; i++ {
		anon.Do("POST", "/v1/auth/login", map[string]string{"username": "demo", "password": "wrong-password-x"}).
			WantError(http.StatusUnauthorized, api.CodeUnauthenticated)
	}
	env.Login("demo", apitest.Password)
	// (Other usernames keep the per-username limit; see internal/api/auth tests.)
}

func mustUserID(t *testing.T, c *apitest.Client) string {
	t.Helper()
	var me struct {
		Principal struct {
			UserID string `json:"user_id"`
		} `json:"principal"`
	}
	c.Do("GET", "/v1/auth/me", nil).Want(http.StatusOK).JSON(&me)
	if me.Principal.UserID == "" {
		t.Fatal("no user_id")
	}
	return me.Principal.UserID
}

func TestDemoDisabledAllowsNormalOperations(t *testing.T) {
	env := apitest.New(t) // Demo.Enabled is false by default
	demoUser, _ := env.User("bob")
	admin := env.Login("alice", apitest.Password)
	bob := env.Login("bob", apitest.Password)
	anon := env.Anon()

	// OAuth server metadata advertises registration_endpoint and DCR works.
	var meta oauth.ServerMetadata
	anon.Do("GET", "/.well-known/oauth-authorization-server", nil).Want(http.StatusOK).JSON(&meta)
	if meta.RegistrationEndpoint == "" {
		t.Fatal("registration_endpoint should be advertised when demo mode is off")
	}
	anon.Do("POST", "/oauth/register", map[string]any{
		"client_name":   "normal-client",
		"redirect_uris": []string{"http://127.0.0.1:8080/cb"},
	}).Want(http.StatusCreated)

	// Export works.
	bob.Do("GET", "/v1/export", nil).Want(http.StatusOK)

	// Creating and revoking an agent API key works.
	ag, err := env.App.Agents.Create(env.Ctx, demoUser, service.CreateAgentInput{Name: "bob-agent", Harness: "test"})
	env.Must(err)
	keyResp := bob.Do("POST", "/v1/agents/"+ag.ID+"/keys", map[string]string{"name": "k1"}).Want(http.StatusCreated)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(keyResp.Body, &created); err != nil || created.ID == "" {
		t.Fatalf("expected created key id, got %s", keyResp.Body)
	}
	bob.Do("DELETE", "/v1/agents/"+ag.ID+"/keys/"+created.ID, nil).Want(http.StatusNoContent)

	// 2FA setup works.
	bob.Do("POST", "/v1/auth/2fa/setup", map[string]string{"password": apitest.Password}).Want(http.StatusOK)

	// Security settings update works.
	admin.Do("PUT", "/v1/settings/security", map[string]bool{"require_2fa": false}).Want(http.StatusOK)

	// Invite creation, preview and revocation work.
	team, err := env.App.Teams.Create(env.Ctx, env.Alice, service.CreateTeamInput{Name: "eng"})
	env.Must(err)
	invResp := admin.Do("POST", "/v1/teams/"+team.Team.ID+"/invites", map[string]any{"role": "member"}).Want(http.StatusCreated)
	var createdInv struct {
		ID   string `json:"id"`
		Code string `json:"code"`
	}
	invResp.JSON(&createdInv)
	anon.Do("GET", "/v1/invites/"+createdInv.Code, nil).Want(http.StatusOK)
	admin.Do("DELETE", "/v1/teams/"+team.Team.ID+"/invites/"+createdInv.ID, nil).Want(http.StatusNoContent)

	// Password change works.
	bob.Do("POST", "/v1/auth/password", map[string]string{
		"old_password": apitest.Password,
		"new_password": "updated-password-456",
	}).Want(http.StatusNoContent)

	// Admin user creation and password reset work.
	uResp := admin.Do("POST", "/v1/users", map[string]any{
		"username": "carol",
		"password": "carol-password-123",
	}).Want(http.StatusCreated)
	var carol domain.User
	uResp.JSON(&carol)
	admin.Do("POST", "/v1/users/"+carol.ID+"/password", map[string]any{
		"password": "carol-password-456",
	}).Want(http.StatusNoContent)
}
