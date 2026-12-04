package auth_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestDemoInstantLogin(t *testing.T) {
	t.Run("disabled returns 404", func(t *testing.T) {
		e := apitest.New(t)
		e.User("demo")
		e.App.Config.Demo.Enabled = false
		e.App.Config.Demo.Username = "demo"

		e.Anon().Do("POST", "/v1/auth/demo", map[string]any{}).WantError(http.StatusNotFound, api.CodeNotFound)
		// Even without JSON body/content-type, disabled demo endpoint returns 404.
		e.Anon().Do("POST", "/v1/auth/demo", nil).WantError(http.StatusNotFound, api.CodeNotFound)
	})

	t.Run("enabled signs in as demo user and issues session cookie", func(t *testing.T) {
		e := apitest.New(t)
		demoUser, _ := e.User("demo")
		e.App.Config.Demo.Enabled = true
		e.App.Config.Demo.Username = "demo"
		e.App.Config.Demo.Password = apitest.Password

		c := e.Anon()
		r := c.Do("POST", "/v1/auth/demo", map[string]any{}).Want(http.StatusOK)
		if cc := r.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", cc)
		}
		ck := sessionCookie(t, r)
		if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" || ck.MaxAge <= 0 {
			t.Errorf("unexpected cookie attributes: %+v", ck)
		}
		if !strings.HasPrefix(ck.Value, "qs_") || r.Contains(ck.Value) {
			t.Errorf("raw token must only be in cookie: %s", r.Body)
		}

		var got auth.LoginResponse
		r.JSON(&got)
		if got.User == nil || got.User.ID != demoUser.UserID || got.User.Username != "demo" {
			t.Fatalf("unexpected login user: %+v", got.User)
		}
		if len(got.CSRFToken) < 32 || got.ExpiresAt.IsZero() {
			t.Fatalf("unexpected login response: %+v", got)
		}

		// Cookie authenticates subsequent requests and CSRF token works on writes.
		c.CSRF = got.CSRFToken
		var me auth.MeResponse
		c.Do("GET", "/v1/auth/me", nil).Want(http.StatusOK).JSON(&me)
		if me.User == nil || me.User.ID != demoUser.UserID || me.CSRFToken != got.CSRFToken {
			t.Fatalf("unexpected /v1/auth/me: %+v", me)
		}
		c.Do("POST", "/v1/projects", map[string]string{"name": "demo-scratch"}).Want(http.StatusCreated)
	})

	t.Run("rejects cross-origin and non-JSON requests", func(t *testing.T) {
		e := apitest.New(t)
		e.User("demo")
		e.App.Config.Demo.Enabled = true
		e.App.Config.Demo.Username = "demo"

		c := e.Anon()
		c.Header.Set("Origin", "https://evil.example")
		c.Do("POST", "/v1/auth/demo", map[string]any{}).WantError(http.StatusForbidden, api.CodeCSRF)

		c2 := e.Anon()
		c2.Header.Set("Sec-Fetch-Site", "cross-site")
		c2.Do("POST", "/v1/auth/demo", map[string]any{}).WantError(http.StatusForbidden, api.CodeCSRF)

		// Missing Content-Type: application/json -> 415.
		req, _ := http.NewRequest("POST", e.Server.URL+"/v1/auth/demo", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		e.Must(err)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("status = %d, want 415", resp.StatusCode)
		}
	})

	t.Run("refuses admin account as demo instant login target", func(t *testing.T) {
		e := apitest.New(t)
		e.App.Config.Demo.Enabled = true
		e.App.Config.Demo.Username = "alice" // alice is admin
		e.Anon().Do("POST", "/v1/auth/demo", map[string]any{}).WantError(http.StatusForbidden, api.CodeForbidden)
	})

	t.Run("rate limits repeated demo logins per IP", func(t *testing.T) {
		e := apitest.New(t)
		e.User("demo")
		e.App.Config.Demo.Enabled = true
		e.App.Config.Demo.Username = "demo"

		var last *apitest.Response
		for i := 0; i < 21; i++ {
			last = e.Anon().Do("POST", "/v1/auth/demo", map[string]any{})
		}
		last.WantError(http.StatusTooManyRequests, api.CodeRateLimited)
		if last.Header.Get("Retry-After") == "" {
			t.Error("missing Retry-After header on 429")
		}
	})
}

func TestLocalTicketLogin(t *testing.T) {
	t.Run("loopback login succeeds, records audit, rejects replay", func(t *testing.T) {
		e := apitest.New(t)
		raw, exp, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
		e.Must(err)
		if len(raw) < 32 {
			t.Fatalf("expected high-entropy ticket, got len=%d", len(raw))
		}
		if d := time.Until(exp); d <= 0 || d > service.LocalTicketTTL+time.Second {
			t.Fatalf("unexpected ticket ttl: %v", d)
		}

		// Verify raw ticket is NOT stored in DB (only SHA-256 hash).
		var rawCount int
		e.Must(e.App.Store.DB().QueryRow(`SELECT COUNT(*) FROM local_login_tickets WHERE token_hash = ?`, raw).Scan(&rawCount))
		if rawCount != 0 {
			t.Fatal("plaintext ticket stored in local_login_tickets")
		}
		sum := sha256.Sum256([]byte(raw))
		hash := hex.EncodeToString(sum[:])
		var hashCount int
		e.Must(e.App.Store.DB().QueryRow(`SELECT COUNT(*) FROM local_login_tickets WHERE token_hash = ? AND used_at IS NULL`, hash).Scan(&hashCount))
		if hashCount != 1 {
			t.Fatalf("expected 1 unused hashed ticket, got %d", hashCount)
		}

		c := e.Anon()
		r := c.Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw}).Want(http.StatusOK)
		if cc := r.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", cc)
		}
		ck := sessionCookie(t, r)
		if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" {
			t.Errorf("unexpected cookie: %+v", ck)
		}
		var got auth.LoginResponse
		r.JSON(&got)
		if got.User == nil || got.User.ID != e.Alice.UserID || len(got.CSRFToken) < 32 {
			t.Fatalf("unexpected login response: %+v", got)
		}

		// Session works on /v1/auth/me.
		var me auth.MeResponse
		c.Do("GET", "/v1/auth/me", nil).Want(http.StatusOK).JSON(&me)
		if me.User == nil || me.User.ID != e.Alice.UserID {
			t.Fatalf("unexpected /v1/auth/me: %+v", me)
		}

		// Audit log recorded auth.local_ticket_login.
		audits, err := e.App.Store.ListAudit(e.Ctx, store.AuditFilter{Actions: []string{"auth.local_ticket_login"}})
		e.Must(err)
		if len(audits) != 1 {
			t.Fatalf("expected 1 auth.local_ticket_login audit entry, got %d", len(audits))
		}
		if audits[0].TargetID != e.Alice.UserID || audits[0].Actor.ID != e.Alice.UserID {
			t.Errorf("unexpected audit entry: %+v", audits[0])
		}

		// Replay is rejected with 401.
		e.Anon().Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw}).
			WantError(http.StatusUnauthorized, api.CodeUnauthenticated)
	})

	t.Run("strict single-use under concurrent redemption", func(t *testing.T) {
		e := apitest.New(t)
		raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
		e.Must(err)

		const workers = 8
		var (
			wg        sync.WaitGroup
			start     = make(chan struct{})
			succeeded atomic.Int32
			rejected  atomic.Int32
		)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				body, _ := json.Marshal(map[string]string{"ticket": raw})
				req, _ := http.NewRequest("POST", e.Server.URL+"/v1/auth/local-ticket", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Errorf("request failed: %v", err)
					return
				}
				resp.Body.Close()
				switch resp.StatusCode {
				case http.StatusOK:
					succeeded.Add(1)
				case http.StatusUnauthorized:
					rejected.Add(1)
				default:
					t.Errorf("unexpected status %d", resp.StatusCode)
				}
			}()
		}
		close(start)
		wg.Wait()

		if succeeded.Load() != 1 || rejected.Load() != workers-1 {
			t.Fatalf("concurrent replay: succeeded=%d rejected=%d, want 1 and %d", succeeded.Load(), rejected.Load(), workers-1)
		}
	})

	t.Run("expired and over-TTL tickets are rejected", func(t *testing.T) {
		e := apitest.New(t)
		now := time.Now().UTC().Truncate(time.Millisecond)
		e.App.Sessions.SetClock(func() time.Time { return now })

		raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
		e.Must(err)

		// Advance clock past 60s TTL.
		now = now.Add(61 * time.Second)
		e.Anon().Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw}).
			WantError(http.StatusUnauthorized, api.CodeUnauthenticated)

		// Manually insert a ticket with a 5-minute TTL (> 60s) and verify rejection.
		overRaw := "over-ttl-ticket-value-0123456789abcdef"
		sum := sha256.Sum256([]byte(overRaw))
		e.Must(e.App.Store.CreateLocalLoginTicket(e.Ctx, &store.LocalLoginTicket{
			TokenHash: hex.EncodeToString(sum[:]),
			UserID:    e.Alice.UserID,
			CreatedAt: now,
			ExpiresAt: now.Add(5 * time.Minute),
		}))
		e.Anon().Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": overRaw}).
			WantError(http.StatusUnauthorized, api.CodeUnauthenticated)
	})

	t.Run("passwordless local admin works without weakening remote login or 2FA policy", func(t *testing.T) {
		e := apitest.New(t)
		// Create a second admin with NO password (mirrors `quipu init` skipping password).
		localAdmin, err := e.App.Users.Create(e.Ctx, domain.SystemPrincipal(), service.CreateUserInput{
			Username: "localadmin",
			IsAdmin:  true,
		})
		e.Must(err)
		if localAdmin.HasPassword {
			t.Fatal("expected passwordless admin")
		}

		// Remote password login remains impossible for passwordless admin.
		e.Anon().Do("POST", "/v1/auth/login", map[string]string{
			"username": "localadmin",
			"password": "anything-at-all",
		}).WantError(http.StatusUnauthorized, api.CodeUnauthenticated)

		// Local ticket login succeeds cleanly with no forced required_actions by default.
		raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, localAdmin.ID)
		e.Must(err)
		c := e.Anon()
		var got auth.LoginResponse
		c.Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw}).Want(http.StatusOK).JSON(&got)
		if got.User == nil || got.User.ID != localAdmin.ID || got.User.HasPassword {
			t.Fatalf("unexpected passwordless login user: %+v", got.User)
		}
		if len(got.RequiredActions) != 0 {
			t.Errorf("expected no required_actions by default, got %v", got.RequiredActions)
		}
		c.Do("GET", "/v1/projects", nil).Want(http.StatusOK)

		// When server-wide require_2fa is enabled, required_actions still enforces enroll_2fa.
		_, err = e.App.MFA.UpdateSettings(e.Ctx, domain.SystemPrincipal(), service.SecuritySettings{Require2FA: true})
		e.Must(err)
		raw2, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, localAdmin.ID)
		e.Must(err)
		var got2 auth.LoginResponse
		e.Anon().Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw2}).Want(http.StatusOK).JSON(&got2)
		if len(got2.RequiredActions) != 1 || got2.RequiredActions[0] != service.ActionEnroll2FA {
			t.Errorf("expected required_actions=[enroll_2fa], got %v", got2.RequiredActions)
		}
	})

	t.Run("strictly enforces direct loopback and rejects proxy headers with 403", func(t *testing.T) {
		e := apitest.New(t)
		h := server.Handler(e.App)

		raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
		e.Must(err)

		send := func(remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]string{"ticket": raw})
			req := httptest.NewRequest("POST", "http://127.0.0.1:7737/v1/auth/local-ticket", bytes.NewReader(body))
			req.RemoteAddr = remoteAddr
			req.Header.Set("Content-Type", "application/json")
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}

		rejectedCases := []struct {
			name       string
			remoteAddr string
			headers    map[string]string
		}{
			{"non-loopback IPv4", "203.0.113.5:54321", nil},
			{"private LAN IPv4", "192.168.1.25:54321", nil},
			{"non-loopback IPv6", "[2001:db8::1]:54321", nil},
			{"loopback with X-Forwarded-For external", "127.0.0.1:54321", map[string]string{"X-Forwarded-For": "203.0.113.5"}},
			{"loopback with X-Forwarded-For loopback", "127.0.0.1:54321", map[string]string{"X-Forwarded-For": "127.0.0.1"}},
			{"loopback with Forwarded header", "127.0.0.1:54321", map[string]string{"Forwarded": "for=127.0.0.1"}},
			{"loopback with X-Real-IP", "127.0.0.1:54321", map[string]string{"X-Real-IP": "127.0.0.1"}},
			{"loopback with Via", "127.0.0.1:54321", map[string]string{"Via": "1.1 nginx"}},
			{"loopback with CF-Connecting-IP", "127.0.0.1:54321", map[string]string{"CF-Connecting-IP": "198.51.100.1"}},
			{"loopback with X-Forwarded-Proto", "127.0.0.1:54321", map[string]string{"X-Forwarded-Proto": "https"}},
			{"loopback cross-origin", "127.0.0.1:54321", map[string]string{"Origin": "https://evil.example"}},
		}

		for _, tc := range rejectedCases {
			t.Run(tc.name, func(t *testing.T) {
				rec := send(tc.remoteAddr, tc.headers)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
				}
			})
		}

		// After all rejected attempts, the ticket must still be unconsumed and
		// succeed on a clean direct IPv6 loopback request.
		rec := send("[::1]:54321", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("direct IPv6 loopback status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("blocks reverse-proxy requests from 127.0.0.1 even without X-Forwarded-For", func(t *testing.T) {
		sendHost := func(h http.Handler, host, remoteAddr string, headers map[string]string, ticket string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]string{"ticket": ticket})
			req := httptest.NewRequest("POST", "http://127.0.0.1:7737/v1/auth/local-ticket", bytes.NewReader(body))
			req.Host = host
			req.RemoteAddr = remoteAddr
			req.Header.Set("Content-Type", "application/json")
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}

		t.Run("nginx Host header with no X-Forwarded-For", func(t *testing.T) {
			e := apitest.New(t)
			h := server.Handler(e.App)
			raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
			e.Must(err)

			for _, host := range []string{"quipu.example.com", "quipu.example.com:443", "quipu", "0.0.0.0:7737", ""} {
				rec := sendHost(h, host, "127.0.0.1:54321", nil, raw)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("host=%q: status = %d, want 403; body = %s", host, rec.Code, rec.Body.String())
				}
			}
			// Ticket still unconsumed; direct loopback Host succeeds.
			rec := sendHost(h, "localhost:7737", "127.0.0.1:54321", nil, raw)
			if rec.Code != http.StatusOK {
				t.Fatalf("localhost host status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
		})

		t.Run("remote server.public_url disables local-ticket even with loopback Host and no proxy headers", func(t *testing.T) {
			e := apitest.New(t)
			e.App.Config.Server.PublicURL = "https://quipu.example.com"
			h := server.Handler(e.App)
			raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
			e.Must(err)

			rec := sendHost(h, "127.0.0.1:7737", "127.0.0.1:54321", nil, raw)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
			}
			// Even with Origin matching public_url, still refused.
			rec2 := sendHost(h, "127.0.0.1:7737", "127.0.0.1:54321", map[string]string{"Origin": "https://quipu.example.com"}, raw)
			if rec2.Code != http.StatusForbidden {
				t.Fatalf("origin=public_url status = %d, want 403; body = %s", rec2.Code, rec2.Body.String())
			}
		})

		t.Run("trusted_proxies covering 127.0.0.1 blocks local-ticket without any X-Forwarded-For", func(t *testing.T) {
			e := apitest.New(t)
			e.App.Config.Server.TrustedProxies = []string{"127.0.0.1", "::1"}
			h := server.Handler(e.App)
			raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
			e.Must(err)

			rec := sendHost(h, "127.0.0.1:7737", "127.0.0.1:54321", nil, raw)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
			}
			recV6 := sendHost(h, "[::1]:7737", "[::1]:54321", nil, raw)
			if recV6.Code != http.StatusForbidden {
				t.Fatalf("ipv6 trusted proxy status = %d, want 403; body = %s", recV6.Code, recV6.Body.String())
			}
		})

		t.Run("non-loopback server.listen disables local-ticket", func(t *testing.T) {
			e := apitest.New(t)
			e.App.Config.Server.Listen = "0.0.0.0:7737"
			h := server.Handler(e.App)
			raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, e.Alice.UserID)
			e.Must(err)

			rec := sendHost(h, "127.0.0.1:7737", "127.0.0.1:54321", nil, raw)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
			}
		})
	})

	t.Run("audits all auth events in passwordless state without leaking raw tickets", func(t *testing.T) {
		e := apitest.New(t)
		h := server.Handler(e.App)
		localAdmin, err := e.App.Users.Create(e.Ctx, domain.SystemPrincipal(), service.CreateUserInput{
			Username: "nopwadmin",
			IsAdmin:  true,
		})
		e.Must(err)

		// 1. Non-loopback password login (both non-empty and empty password) must fail and be audited.
		for _, pw := range []string{"some-password", ""} {
			body, _ := json.Marshal(map[string]string{"username": "nopwadmin", "password": pw})
			req := httptest.NewRequest("POST", "http://quipu.example.com/v1/auth/login", bytes.NewReader(body))
			req.RemoteAddr = "203.0.113.42:54321"
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("password=%q status = %d, want 401", pw, rec.Code)
			}
		}

		// 2. Rejected proxy local-ticket attempt is audited.
		raw, _, err := e.App.Sessions.IssueLocalLoginTicket(e.Ctx, localAdmin.ID)
		e.Must(err)
		{
			body, _ := json.Marshal(map[string]string{"ticket": raw})
			req := httptest.NewRequest("POST", "http://quipu.example.com/v1/auth/local-ticket", bytes.NewReader(body))
			req.RemoteAddr = "127.0.0.1:54321"
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("proxied host status = %d, want 403", rec.Code)
			}
		}

		// 3. Direct loopback local-ticket login succeeds and is audited; replay fails and is audited; logout is audited.
		c := e.Anon()
		var lr auth.LoginResponse
		c.Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw}).Want(http.StatusOK).JSON(&lr)
		c.CSRF = lr.CSRFToken
		e.Anon().Do("POST", "/v1/auth/local-ticket", map[string]string{"ticket": raw}).WantError(http.StatusUnauthorized, api.CodeUnauthenticated)
		c.Do("POST", "/v1/auth/logout", nil).Want(http.StatusNoContent)

		wantMin := map[string]int{
			"auth.login_failed":        2,
			"auth.local_ticket_login":  1,
			"auth.local_ticket_failed": 2,
			"auth.logout":              1,
		}
		for action, minCount := range wantMin {
			entries, err := e.App.Store.ListAudit(e.Ctx, store.AuditFilter{Actions: []string{action}})
			e.Must(err)
			if len(entries) < minCount {
				t.Errorf("audit %s count = %d, want >= %d", action, len(entries), minCount)
			}
			for _, ent := range entries {
				for _, v := range ent.Meta {
					if s, ok := v.(string); ok && strings.Contains(s, raw) {
						t.Errorf("audit %s leaked raw ticket in meta: %+v", action, ent.Meta)
					}
				}
			}
		}
	})
}
