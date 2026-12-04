package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
)

// contains reports whether out contains want, ignoring runs of spaces.
func contains(out, want string) bool {
	norm := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	return strings.Contains(norm(out), norm(want))
}

func openTestApp(t *testing.T, home string) *app.App {
	t.Helper()
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), cfg, app.NewLogger(cfg.Log, io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func TestInitNonInteractiveProvider(t *testing.T) {
	srv := providertest.New("test-key-123")
	defer srv.Close()
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_ADMIN_PASSWORD", "correct horse battery")
	t.Setenv("QUIPU_INIT_API_KEY", "test-key-123")
	t.Setenv("QUIPU_INIT_PROVIDER", "openai")

	// The base URL ends with /v1, as OpenAI documents it.
	code, out, errOut := run(t, "--home", home, "init", "--username", "tester", "--non-interactive",
		"--base-url", srv.URL+"/v1", "--llm-model", "fake-chat", "--embedding-model", "text-embedding-3-large")
	if code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	for _, want := range []string{
		"Web password: set (from the environment)",
		"LLM:           openai fake-chat at " + srv.URL + "/v1 (from database)",
		"Embedding:     openai text-embedding-3-large",
		"LLM test:      ok",
		"Embedding test: ok",
		"quipu install claude-code",
	} {
		if !contains(out, want) {
			t.Errorf("init output missing %q:\n%s", want, out)
		}
	}
	// The key is stored encrypted in the database, never in config.toml.
	b, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if strings.Contains(string(b), "test-key-123") {
		t.Error("API key written to config.toml")
	}
	if _, err := os.Stat(filepath.Join(home, provider.SecretKeyFile)); err != nil {
		t.Errorf("secret key: %v", err)
	}

	// Running init again keeps everything and does not prompt or reconfigure.
	t.Setenv("QUIPU_INIT_PROVIDER", "")
	t.Setenv("QUIPU_ADMIN_PASSWORD", "")
	code, out, _ = run(t, "--home", home, "init", "--skip-provider-test")
	if code != 0 || !strings.Contains(out, "tester (exists)") || !contains(out, "Web password: set") ||
		!contains(out, "LLM: openai fake-chat") {
		t.Errorf("second init: %d %s", code, out)
	}

	a := openTestApp(t, home)
	if eff := a.Providers.Current(provider.KindEmbedding); eff.APIKey != "test-key-123" || eff.Dim != 3072 {
		t.Errorf("embedding = %+v", eff.View())
	}
}

func TestInitProviderErrors(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	code, _, errOut := run(t, "--home", home, "init", "--provider", "anthropic", "--llm-model", "x")
	if code == 0 || !strings.Contains(errOut, "want openai, gemini or none") {
		t.Errorf("bad provider: %d %s", code, errOut)
	}
	code, _, errOut = run(t, "--home", home, "init", "--provider", "openai")
	if code == 0 || !strings.Contains(errOut, "--llm-model") {
		t.Errorf("no models: %d %s", code, errOut)
	}
	// A remote endpoint without a key is reported, not fatal.
	t.Setenv("QUIPU_INIT_API_KEY", "")
	code, out, errOut := run(t, "--home", home, "init", "--provider", "gemini", "--llm-model", "gemini-x")
	if code != 0 || !strings.Contains(out, "not saved") || !strings.Contains(out, "api_key is not set") {
		t.Errorf("missing key: %d %s %s", code, out, errOut)
	}
	code, out, _ = run(t, "--home", home, "init", "--provider", "none")
	if code != 0 || !strings.Contains(out, "skipped") {
		t.Errorf("none: %d %s", code, out)
	}
}

// scripted answers questions in order.
type scripted struct {
	answers []string
	asked   []string
}

func (s *scripted) next(q string) (string, error) {
	s.asked = append(s.asked, q)
	if len(s.answers) == 0 {
		return "", io.EOF
	}
	v := s.answers[0]
	s.answers = s.answers[1:]
	return v, nil
}

func (s *scripted) Ask(q, def string) (string, error) {
	v, err := s.next(q)
	if err == nil && v == "" {
		v = def
	}
	return v, err
}
func (s *scripted) Secret(q string) (string, error) { return s.next(q) }
func (s *scripted) Say(string, ...any)              {}

func TestInitInteractiveProvider(t *testing.T) {
	srv := providertest.New("k-interactive")
	defer srv.Close()
	home := filepath.Join(t.TempDir(), "qh")
	if code, out, errOut := run(t, "--home", home, "init"); code != 0 {
		t.Fatalf("init: %s %s", out, errOut)
	}
	a := openTestApp(t, home)
	env := func(string) string { return "" }

	// "bogus" is re-asked; empty embedding answer takes the Gemini default.
	pr := &scripted{answers: []string{"bogus", "gemini", srv.URL, "k-interactive", "gemini-chat", ""}}
	lines, err := initProvider(context.Background(), a, initFlags{}, pr, env)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"LLM:           gemini gemini-chat", "Embedding:     gemini gemini-embedding-001", "LLM test:      ok", "Embedding test: ok"} {
		if !contains(joined, want) {
			t.Errorf("missing %q in\n%s\nasked %q", want, joined, pr.asked)
		}
	}
	if eff := a.Providers.Current(provider.KindEmbedding); eff.Dim != 768 {
		t.Errorf("gemini dim = %d", eff.Dim)
	}

	// Configured already: no questions.
	pr = &scripted{}
	if _, err := initProvider(context.Background(), a, initFlags{}, pr, env); err != nil || len(pr.asked) != 0 {
		t.Errorf("configured: %v asked %q", err, pr.asked)
	}
}

func TestInitInteractiveNone(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	if code, _, _ := run(t, "--home", home, "init"); code != 0 {
		t.Fatal("init failed")
	}
	a := openTestApp(t, home)
	for _, answers := range [][]string{{""}, {"none"}, nil, {"openai", "", "", "-", "-"}} {
		pr := &scripted{answers: answers}
		lines, err := initProvider(context.Background(), a, initFlags{}, pr, func(string) string { return "" })
		if err != nil || !strings.Contains(strings.Join(lines, "\n"), "not configured") {
			t.Errorf("%q: %v %q", answers, err, lines)
		}
	}
	if a.Providers.Current(provider.KindLLM).Enabled() {
		t.Error("provider configured")
	}
}

func TestServeBanner(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	if code, _, _ := run(t, "--home", home, "init"); code != 0 {
		t.Fatal("init failed")
	}
	a := openTestApp(t, home)
	var b bytes.Buffer
	printServeBanner(context.Background(), &b, a, "127.0.0.1:7737")
	out := b.String()
	for _, want := range []string{"Web UI  http://127.0.0.1:7737/", "MCP     http://127.0.0.1:7737/mcp", "quipu open", "quipu user passwd",
		"quipu install claude-code --create-agent", "model provider", "quipu doctor"} {
		if !strings.Contains(out, want) {
			t.Errorf("banner missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "reachable from other machines") {
		t.Errorf("loopback warned:\n%s", out)
	}
	b.Reset()
	printServeBanner(context.Background(), &b, a, "[::]:9000")
	if out := b.String(); !strings.Contains(out, "http://127.0.0.1:9000/mcp") || !strings.Contains(out, "reachable from other machines") ||
		!strings.Contains(out, "no Web login password") || !strings.Contains(out, "quipu user passwd") {
		t.Errorf("wildcard banner:\n%s", out)
	}

	// Startup logger warning fires on non-loopback or remote public_url when admin has no password,
	// and stays silent on pure loopback.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	warnPasswordlessNonLoopback(context.Background(), a, logger)
	if logBuf.Len() != 0 {
		t.Errorf("unexpected loopback warning: %s", logBuf.String())
	}

	a.Config.Server.Listen = "0.0.0.0:7737"
	warnPasswordlessNonLoopback(context.Background(), a, logger)
	if !strings.Contains(logBuf.String(), "no Web login password") || !strings.Contains(logBuf.String(), "quipu user passwd") {
		t.Errorf("missing non-loopback warning: %s", logBuf.String())
	}

	logBuf.Reset()
	a.Config.Server.Listen = "127.0.0.1:7737"
	a.Config.Server.PublicURL = "https://quipu.example.com"
	warnPasswordlessNonLoopback(context.Background(), a, logger)
	if !strings.Contains(logBuf.String(), "no Web login password") {
		t.Errorf("missing remote public_url warning: %s", logBuf.String())
	}
}

func TestInitPasswordLoopbackBehavior(t *testing.T) {
	newCmd := func(stdin string) *cobra.Command {
		c := &cobra.Command{}
		c.SetContext(context.Background())
		c.SetIn(strings.NewReader(stdin))
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		return c
	}

	for _, listen := range []string{"127.0.0.1:7737", "[::1]:7737", "localhost:7737"} {
		t.Run("interactive skips password on loopback "+listen, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "qh")
			t.Setenv("QUIPU_LISTEN", listen)
			if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
				t.Fatalf("seed init: %d %s %s", code, out, errOut)
			}
			a := openTestApp(t, home)
			res, err := a.Users.Bootstrap(context.Background(), "solo")
			if err != nil {
				t.Fatal(err)
			}

			prompted := false
			prev := initPasswordReader
			t.Cleanup(func() { initPasswordReader = prev })
			initPasswordReader = func(*cobra.Command, bool, string, bool) (string, error) {
				prompted = true
				return "should-not-be-called", nil
			}

			state, err := initPassword(newCmd(""), a, res, initFlags{temporaryPW: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if prompted {
				t.Fatalf("interactive loopback init unexpectedly prompted for password on %s", listen)
			}
			for _, want := range []string{"not set", "quipu open", "quipu user passwd", "2FA"} {
				if !strings.Contains(state, want) {
					t.Errorf("state %q missing %q", state, want)
				}
			}
		})
	}

	for _, listen := range []string{"0.0.0.0:7737", "[::]:7737", "192.168.1.10:7737"} {
		t.Run("interactive prompts for password on non-loopback "+listen, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "qh")
			t.Setenv("QUIPU_LISTEN", listen)
			if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
				t.Fatalf("seed init: %d %s %s", code, out, errOut)
			}
			a := openTestApp(t, home)
			res, err := a.Users.Bootstrap(context.Background(), "teamadmin")
			if err != nil {
				t.Fatal(err)
			}

			prompted := false
			prev := initPasswordReader
			t.Cleanup(func() { initPasswordReader = prev })
			initPasswordReader = func(_ *cobra.Command, fromStdin bool, prompt string, optional bool) (string, error) {
				prompted = true
				if fromStdin || !optional || !strings.Contains(prompt, "Web login password") {
					t.Errorf("unexpected prompt args: fromStdin=%v prompt=%q optional=%v", fromStdin, prompt, optional)
				}
				return "strong-team-pass-9", nil
			}

			state, err := initPassword(newCmd(""), a, res, initFlags{temporaryPW: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if !prompted {
				t.Fatalf("expected password prompt on non-loopback %s", listen)
			}
			if state != "set" {
				t.Errorf("state = %q, want set", state)
			}
			if !canLogin(t, home, res.User.Username, "strong-team-pass-9") {
				t.Fatal("expected password set by interactive prompt to work")
			}
		})
	}

	t.Run("loopback still honors --password-stdin, env var, and --temporary-password", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "qh-stdin")
		code, out, errOut := runIn(t, "stdin-pass-12345\n", "--home", home, "init", "--password-stdin", "--temporary-password=false", "--provider", "none")
		if code != 0 || !strings.Contains(out, "Web password:   set\n") {
			t.Fatalf("stdin init: %d %s %s", code, out, errOut)
		}

		homeEnv := filepath.Join(t.TempDir(), "qh-env")
		t.Setenv("QUIPU_ADMIN_PASSWORD", "env-pass-12345")
		code, out, errOut = run(t, "--home", homeEnv, "init", "--provider", "none")
		if code != 0 || !strings.Contains(out, "set (from the environment); change it at the first Web sign-in") {
			t.Fatalf("env init: %d %s %s", code, out, errOut)
		}
	})

	t.Run("loopback init output mentions quipu open, quipu user passwd, and 2FA", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "qh-out")
		code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none")
		if code != 0 {
			t.Fatalf("init failed: %d %s %s", code, out, errOut)
		}
		for _, want := range []string{"quipu open", "quipu user passwd", "2FA"} {
			if !strings.Contains(out, want) {
				t.Errorf("init output missing %q:\n%s", want, out)
			}
		}
	})
}

func TestServiceInstall(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	if code, _, _ := run(t, "--home", home, "init"); code != 0 {
		t.Fatal("init failed")
	}
	t.Setenv("HOME", t.TempDir())
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	var calls []string
	old := runCommand
	runCommand = func(_ io.Writer, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	defer func() { runCommand = old }()

	code, out, _ := run(t, "--home", home, "service", "install", "--dry-run")
	if code != 0 || !strings.Contains(out, "ExecStart=") || !strings.Contains(out, "serve --quiet --home "+home) || len(calls) != 0 {
		t.Errorf("dry run: %d %s %q", code, out, calls)
	}
	unit := filepath.Join(xdg, "systemd", "user", "quipu.service")
	if _, err := os.Stat(unit); err == nil {
		t.Error("dry run wrote the unit")
	}
	code, out, errOut := run(t, "--home", home, "service", "install")
	if code != 0 || !strings.Contains(out, "started") {
		t.Fatalf("install: %d %s %s", code, out, errOut)
	}
	if b, err := os.ReadFile(unit); err != nil || !strings.Contains(string(b), "WantedBy=default.target") {
		t.Errorf("unit: %v %s", err, b)
	}
	if strings.Join(calls, ";") != "systemctl --user daemon-reload;systemctl --user enable --now quipu.service;systemctl --user restart quipu.service" {
		t.Errorf("calls = %q", calls)
	}
	calls = nil
	if code, out, _ := run(t, "--home", home, "service", "uninstall"); code != 0 || !strings.Contains(out, "removed") {
		t.Errorf("uninstall: %d %s", code, out)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Errorf("unit still there: %v", err)
	}
	if len(calls) == 0 || !strings.HasPrefix(calls[0], "systemctl --user disable --now") {
		t.Errorf("uninstall calls = %q", calls)
	}

	// Before init: refused.
	if code, _, errOut := run(t, "--home", filepath.Join(t.TempDir(), "none"), "service", "install", "--dry-run"); code == 0 || !strings.Contains(errOut, "quipu init") {
		t.Errorf("before init: %d %s", code, errOut)
	}
}

func TestServiceRendering(t *testing.T) {
	u := string(systemdUnit([]string{"/opt/my apps/quipu", "serve", "--home", "/h/100%"}))
	if !strings.Contains(u, `ExecStart="/opt/my apps/quipu" serve --home "/h/100%%"`) {
		t.Errorf("unit:\n%s", u)
	}
	p := string(launchdPlist([]string{"/Users/a&b/quipu", "serve"}, "/Users/a&b/.quipu/quipu.log"))
	for _, want := range []string{"<string>com.quipumem.quipu</string>", "<string>/Users/a&amp;b/quipu</string>", "<string>serve</string>", "<key>RunAtLoad</key>"} {
		if !strings.Contains(p, want) {
			t.Errorf("plist missing %q:\n%s", want, p)
		}
	}
	if _, err := servicePath("windows"); err == nil {
		t.Error("windows supported?")
	}
}
