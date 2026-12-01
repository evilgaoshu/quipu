package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
)

func newServer(t *testing.T, mut func(*config.Config)) (*httptest.Server, *app.App) {
	t.Helper()
	cfg := config.Default(t.TempDir())
	if mut != nil {
		mut(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if _, err := a.Users.Bootstrap(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(a))
	t.Cleanup(srv.Close)
	return srv, a
}

func login(t *testing.T, srv *httptest.Server, user, xff string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"wrong-password"}`, user)))
	req.Header.Set("Content-Type", "application/json")
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// exhaust fails logins (with distinct usernames, so only the per-IP limit
// applies) until the server answers 429.
func exhaust(t *testing.T, srv *httptest.Server, xff string) {
	t.Helper()
	for i := 0; i < 40; i++ {
		if login(t, srv, fmt.Sprintf("nobody%d", i), xff) == http.StatusTooManyRequests {
			return
		}
	}
	t.Fatal("login rate limit never triggered")
}

func TestLoginRateLimitBehindTrustedProxy(t *testing.T) {
	srv, a := newServer(t, func(c *config.Config) { c.Server.TrustedProxies = []string{"127.0.0.0/8", "::1"} })
	exhaust(t, srv, "198.51.100.1")
	// Another client behind the same proxy has its own bucket...
	if code := login(t, srv, "someone", "198.51.100.2"); code != http.StatusUnauthorized {
		t.Fatalf("second client: %d, want 401", code)
	}
	// ...and a client cannot escape its bucket by prepending addresses: the
	// proxy appends the real one, which is what counts.
	if code := login(t, srv, "someone2", "203.0.113.7, 198.51.100.1"); code != http.StatusTooManyRequests {
		t.Fatalf("prepended address: %d, want 429", code)
	}
	// The audit log records the forwarded client address.
	var meta string
	if err := a.Store.QueryRow(context.Background(), `SELECT meta FROM audit_log WHERE action = 'auth.login_failed'
		AND meta LIKE '%"someone"%'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(meta), &m)
	if m["ip"] != "198.51.100.2" {
		t.Errorf("audit ip = %v (meta %s)", m["ip"], meta)
	}
}

func TestForwardingHeadersIgnoredFromUntrustedPeers(t *testing.T) {
	// Default: no trusted proxies. The test client is the TCP peer; any
	// X-Forwarded-For it sends is spoofed and must not move it to another
	// bucket.
	srv, _ := newServer(t, nil)
	exhaust(t, srv, "198.51.100.1")
	if code := login(t, srv, "someone", "198.51.100.2"); code != http.StatusTooManyRequests {
		t.Fatalf("spoofed X-Forwarded-For escaped the limit: %d", code)
	}
	// A proxy list that does not include the peer changes nothing either.
	srv2, _ := newServer(t, func(c *config.Config) { c.Server.TrustedProxies = []string{"10.0.0.0/8"} })
	exhaust(t, srv2, "198.51.100.1")
	if code := login(t, srv2, "someone", "198.51.100.2"); code != http.StatusTooManyRequests {
		t.Fatalf("untrusted peer: %d", code)
	}
}

// slowBody sends the headers of a request whose body never finishes and
// returns the raw response.
func slowBody(t *testing.T, srv *httptest.Server, method, path, contentType string) string {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: x\r\nContent-Type: %s\r\nContent-Length: 1000\r\n\r\n{\"username\":", method, path, contentType)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no response to a stalled body: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	return fmt.Sprintf("%d %s", resp.StatusCode, b)
}

func TestSlowRequestBodyTimesOut(t *testing.T) {
	srv, _ := newServer(t, func(c *config.Config) {
		c.Server.ReadTimeout = config.Duration(300 * time.Millisecond)
	})
	start := time.Now()
	got := slowBody(t, srv, "POST", "/v1/auth/login", "application/json")
	if !strings.HasPrefix(got, "408 ") || !strings.Contains(got, "request_timeout") {
		t.Errorf("stalled JSON body: %s", got)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestReadTimeoutDoesNotCutResponses(t *testing.T) {
	// A short body deadline must neither affect requests without a body
	// nor bodies sent in time, however long the response then takes.
	srv, a := newServer(t, func(c *config.Config) {
		c.Server.ReadTimeout = config.Duration(200 * time.Millisecond)
	})
	_ = a
	// Keep-alive connection: a POST with a body, a pause longer than the
	// deadline, then more requests on the same connection.
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
	for i := 0; i < 2; i++ {
		resp, err := client.Post(srv.URL+"/v1/auth/login", "application/json", strings.NewReader(`{"username":"alice","password":"nope-nope"}`))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("login: %d", resp.StatusCode)
		}
		time.Sleep(400 * time.Millisecond)
		resp, err = client.Get(srv.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("healthz: %d", resp.StatusCode)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	srv, _ := newServer(t, nil)
	for _, p := range []string{"/healthz", "/v1/nope", "/"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-inline") {
			t.Errorf("%s: CSP %q", p, csp)
		}
		if resp.Header.Get("X-Frame-Options") != "DENY" || resp.Header.Get("Cross-Origin-Resource-Policy") != "same-origin" {
			t.Errorf("%s: headers %v", p, resp.Header)
		}
	}
}
