package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/server"
)

func TestOpenCommandEndToEnd(t *testing.T) {
	home := t.TempDir()

	// 1. Initialize a passwordless local admin (matching default `quipu init`).
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), []string{
		"--home", home, "init", "--non-interactive", "--provider", "none", "--username", "localdev",
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("init failed (%d): %s %s", code, out.String(), errOut.String())
	}

	// 2. Start a real local loopback server backed by the same DB.
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), cfg, app.NewLogger(cfg.Log, io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	srv := httptest.NewServer(server.Handler(a))
	t.Cleanup(srv.Close)

	// Point config.toml server.listen at the running loopback httptest server.
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, config.FileName)
	if err := os.WriteFile(cfgPath, []byte("[server]\nlisten = \""+u.Host+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. `quipu open --no-browser` prints URL with #local_ticket=<raw> fragment.
	out.Reset()
	errOut.Reset()
	code = Execute(context.Background(), []string{"--home", home, "open", "--no-browser"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("open --no-browser failed (%d): stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	gotURL := strings.TrimSpace(out.String())
	parsed, err := url.Parse(gotURL)
	if err != nil {
		t.Fatalf("invalid URL %q: %v", gotURL, err)
	}
	if parsed.Scheme != "http" || parsed.Host != u.Host || parsed.Path != "/login" {
		t.Fatalf("unexpected URL base/path: %q", gotURL)
	}
	if parsed.RawQuery != "" {
		t.Fatalf("ticket must never be in query string: %q", gotURL)
	}
	if !strings.HasPrefix(parsed.Fragment, "local_ticket=") {
		t.Fatalf("expected #local_ticket= fragment, got %q", gotURL)
	}
	rawTicket := strings.TrimPrefix(parsed.Fragment, "local_ticket=")
	if len(rawTicket) < 32 {
		t.Fatalf("ticket too short: %q", rawTicket)
	}

	// 4. Exchange the ticket at POST /v1/auth/local-ticket and verify session works.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"ticket": rawTicket})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/auth/local-ticket", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local-ticket exchange status = %d, want 200", resp.StatusCode)
	}

	meResp, err := client.Get(srv.URL + "/v1/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	defer meResp.Body.Close()
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/auth/me status = %d, want 200", meResp.StatusCode)
	}
	var me struct {
		User struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	if err := json.NewDecoder(meResp.Body).Decode(&me); err != nil {
		t.Fatal(err)
	}
	if me.User.Username != "localdev" {
		t.Errorf("signed-in username = %q, want localdev", me.User.Username)
	}

	// 5. `quipu open --no-browser --path /injections` sets ?next=%2Finjections and #local_ticket=.
	out.Reset()
	errOut.Reset()
	code = Execute(context.Background(), []string{
		"--home", home, "open", "--no-browser", "--path", "/injections",
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("open --path failed (%d): %s", code, errOut.String())
	}
	parsedPath, err := url.Parse(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if parsedPath.Query().Get("next") != "/injections" {
		t.Errorf("next query = %q, want /injections (url=%s)", parsedPath.Query().Get("next"), out.String())
	}
	if !strings.HasPrefix(parsedPath.Fragment, "local_ticket=") {
		t.Errorf("missing #local_ticket= fragment: %s", out.String())
	}

	// 6. Browser-open mode invokes openLocalBrowser and does not print raw ticket to stdout.
	prevOpener := openLocalBrowser
	t.Cleanup(func() { openLocalBrowser = prevOpener })
	var openedURL string
	openLocalBrowser = func(u string) error {
		openedURL = u
		return nil
	}
	out.Reset()
	errOut.Reset()
	code = Execute(context.Background(), []string{"--home", home, "open"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("open (browser mode) failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(openedURL, "#local_ticket=") {
		t.Errorf("browser opener did not receive ticket URL: %q", openedURL)
	}
	if strings.Contains(out.String(), "local_ticket=") {
		t.Errorf("stdout should not leak raw ticket when browser opened: %q", out.String())
	}
}

func TestOpenCommandErrors(t *testing.T) {
	home := t.TempDir()
	var out, errOut bytes.Buffer
	if code := Execute(context.Background(), []string{
		"--home", home, "init", "--non-interactive", "--provider", "none",
	}, &out, &errOut); code != 0 {
		t.Fatalf("init failed: %s", errOut.String())
	}

	t.Run("rejects non-loopback server URL", func(t *testing.T) {
		t.Setenv("QUIPU_SERVER_URL", "https://quipu.example.com")
		out.Reset()
		errOut.Reset()
		code := Execute(context.Background(), []string{"--home", home, "open", "--no-browser"}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit for remote server, got stdout=%q", out.String())
		}
		if !strings.Contains(errOut.String(), "loopback") {
			t.Errorf("expected loopback error, got %q", errOut.String())
		}
	})

	t.Run("rejects non-loopback server.listen", func(t *testing.T) {
		t.Setenv("QUIPU_LISTEN", "0.0.0.0:7737")
		out.Reset()
		errOut.Reset()
		code := Execute(context.Background(), []string{"--home", home, "open", "--no-browser"}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit for non-loopback listen, got stdout=%q", out.String())
		}
		if !strings.Contains(errOut.String(), "loopback") {
			t.Errorf("expected loopback error, got %q", errOut.String())
		}
	})

	t.Run("rejects remote server.public_url (reverse proxy mode)", func(t *testing.T) {
		t.Setenv("QUIPU_PUBLIC_URL", "https://quipu.example.com")
		out.Reset()
		errOut.Reset()
		code := Execute(context.Background(), []string{"--home", home, "open", "--no-browser"}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit for remote public_url, got stdout=%q", out.String())
		}
		if !strings.Contains(errOut.String(), "public_url") {
			t.Errorf("expected public_url error, got %q", errOut.String())
		}
	})

	t.Run("rejects loopback in server.trusted_proxies", func(t *testing.T) {
		t.Setenv("QUIPU_TRUSTED_PROXIES", "127.0.0.1,::1")
		out.Reset()
		errOut.Reset()
		code := Execute(context.Background(), []string{"--home", home, "open", "--no-browser"}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit for loopback trusted proxy, got stdout=%q", out.String())
		}
		if !strings.Contains(errOut.String(), "trusted_proxies") {
			t.Errorf("expected trusted_proxies error, got %q", errOut.String())
		}
	})

	t.Run("rejects unsafe --path", func(t *testing.T) {
		out.Reset()
		errOut.Reset()
		code := Execute(context.Background(), []string{
			"--home", home, "open", "--no-browser", "--path", "//evil.example",
		}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit for unsafe --path")
		}
		if !strings.Contains(errOut.String(), "--path") {
			t.Errorf("expected --path validation error, got %q", errOut.String())
		}
	})

	t.Run("helpful error when local server is not running", func(t *testing.T) {
		// Start and immediately close a server to get an unused loopback port.
		closedSrv := httptest.NewServer(http.NewServeMux())
		addr := closedSrv.Listener.Addr().String()
		closedSrv.Close()

		t.Setenv("QUIPU_LISTEN", addr)
		out.Reset()
		errOut.Reset()
		code := Execute(context.Background(), []string{"--home", home, "open", "--no-browser"}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit when server unreachable")
		}
		msg := errOut.String()
		if !strings.Contains(msg, "quipu service install") || !strings.Contains(msg, "quipu serve") {
			t.Errorf("expected helpful start instructions, got %q", msg)
		}
	})
}
