package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/install"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
)

func TestInitBackgroundServiceInteractiveAndFlag(t *testing.T) {
	oldCmd := runCommand
	oldActive := queryServiceActive
	oldHealth := probeServerHealth
	defer func() {
		runCommand = oldCmd
		queryServiceActive = oldActive
		probeServerHealth = oldHealth
	}()

	var calls []string
	runCommand = func(_ io.Writer, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	queryServiceActive = func(string) bool { return false }
	healthReady := false
	probeServerHealth = func(context.Context, string) bool { return healthReady }

	t.Run("interactive default yes installs and starts service", func(t *testing.T) {
		calls = nil
		healthReady = false
		home := filepath.Join(t.TempDir(), "qh")
		xdg := t.TempDir()
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", xdg)
		if code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
			t.Fatalf("seed init: %d %s %s", code, out, errOut)
		}
		cfg, err := config.Load(config.Options{Home: home})
		if err != nil {
			t.Fatal(err)
		}
		pr := &scripted{answers: []string{""}} // Enter accepts default "y"
		var out bytes.Buffer
		// Simulate server becoming reachable after start.
		runCommand = func(_ io.Writer, name string, args ...string) error {
			calls = append(calls, name+" "+strings.Join(args, " "))
			healthReady = true
			return nil
		}
		line, running, err := initService(context.Background(), &out, &globalFlags{home: home}, cfg, initFlags{}, false, pr, func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		if !running || !strings.Contains(line, "running at") {
			t.Fatalf("expected running service, got line=%q running=%v out=%s", line, running, out.String())
		}
		if len(pr.asked) != 1 || !strings.Contains(pr.asked[0], "background service") {
			t.Fatalf("asked = %q", pr.asked)
		}
		if len(calls) == 0 {
			t.Fatal("expected systemctl/launchctl calls")
		}
	})

	t.Run("interactive declining skips service", func(t *testing.T) {
		calls = nil
		healthReady = false
		home := filepath.Join(t.TempDir(), "qh")
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if code, _, _ := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
			t.Fatal("seed init failed")
		}
		cfg, _ := config.Load(config.Options{Home: home})
		pr := &scripted{answers: []string{"n"}}
		var out bytes.Buffer
		line, running, err := initService(context.Background(), &out, &globalFlags{home: home}, cfg, initFlags{}, false, pr, func(string) string { return "" })
		if err != nil || running || line != "" || len(calls) != 0 {
			t.Fatalf("declined: err=%v running=%v line=%q calls=%q", err, running, line, calls)
		}
	})

	t.Run("non-interactive --service flag installs and starts", func(t *testing.T) {
		calls = nil
		healthReady = true
		home := filepath.Join(t.TempDir(), "qh")
		xdg := t.TempDir()
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", xdg)
		code, out, errOut := run(t, "--home", home, "init", "--non-interactive", "--provider", "none", "--extractor", "auto", "--service")
		if code != 0 {
			t.Fatalf("init --service: %d %s %s", code, out, errOut)
		}
		if !strings.Contains(out, "Service:") || !strings.Contains(out, "running at") {
			t.Errorf("missing running service line:\n%s", out)
		}
		if strings.Contains(out, "quipu serve") {
			t.Errorf("Next steps should not ask user to run quipu serve when service is running:\n%s", out)
		}
		if !strings.Contains(out, "quipu install claude-code") {
			t.Errorf("Next steps missing quipu install claude-code:\n%s", out)
		}
	})
}

func TestInstallZeroEnvAutoAgentAndMCPStdioCLI(t *testing.T) {
	userHome := t.TempDir()
	quipuHome := filepath.Join(userHome, ".quipu")
	t.Setenv("HOME", userHome)
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_PROFILE", "")

	if code, out, errOut := run(t, "--home", quipuHome, "init", "--non-interactive", "--provider", "none", "--extractor", "auto"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}

	// Install claude-code WITHOUT --create-agent: auto-creates local agent, writes stdio MCP + command hooks,
	// stores key in client.toml (mode 0600), and does NOT ask to export QUIPU_API_KEY.
	code, out, errOut := run(t, "--home", quipuHome, "install", "claude-code", "--quipu-bin", "/opt/quipu/bin/quipu")
	if code != 0 {
		t.Fatalf("install claude-code: %d\nout=%s\nerr=%s", code, out, errOut)
	}
	if strings.Contains(out, "export QUIPU_API_KEY") {
		t.Errorf("zero-env install should not ask to export QUIPU_API_KEY:\n%s", out)
	}
	if !strings.Contains(out, "no environment variables needed") {
		t.Errorf("install output should confirm zero env vars:\n%s", out)
	}
	// client.toml must exist with mode 0600 and a key for claude-code.
	clientPath := hook.ClientConfigPath(quipuHome)
	st, err := os.Stat(clientPath)
	if err != nil {
		t.Fatalf("client.toml missing: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("client.toml mode = %04o, want 0600", st.Mode().Perm())
	}
	cc, err := hook.LoadClientConfig(quipuHome)
	if err != nil || cc.Keys["claude-code"] == "" {
		t.Fatalf("client.toml missing claude-code key: err=%v cc=%+v", err, cc)
	}
	// Generated harness files must contain NO key and NO env var reference, and user-scope files must be 0600.
	for _, p := range []string{
		filepath.Join(userHome, ".claude", "settings.json"),
		filepath.Join(userHome, ".claude.json"),
	} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if strings.Contains(string(raw), cc.Keys["claude-code"]) || strings.Contains(string(raw), "QUIPU_API_KEY") {
			t.Errorf("%s leaked key or env var:\n%s", p, raw)
		}
		fi, _ := os.Stat(p)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %04o, want 0600", p, fi.Mode().Perm())
		}
	}

	// Re-running install claude-code is idempotent (does not create a second agent).
	code, out, errOut = run(t, "--home", quipuHome, "install", "claude-code", "--quipu-bin", "/opt/quipu/bin/quipu")
	if code != 0 || !strings.Contains(out, "already up to date") {
		t.Fatalf("second install not idempotent: code=%d out=%s err=%s", code, out, errOut)
	}

	// Start a real HTTP server backed by this DB and test `quipu mcp stdio --harness claude-code`
	// reading the key purely from client.toml (no QUIPU_API_KEY in env!).
	a := openTestApp(t, quipuHome)
	p, err := defaultUser(context.Background(), a, "")
	if err != nil {
		t.Fatal(err)
	}
	projs, err := a.Projects.List(context.Background(), p)
	if err != nil || len(projs) == 0 {
		t.Fatalf("projects: %v %d", err, len(projs))
	}
	if _, err := a.Memories.Create(context.Background(), p, service.CreateMemoryInput{
		ProjectID: projs[0].Project.ID,
		Content:   "Use make test-all before opening a PR.",
		Kind:      domain.KindProcedure,
		Mode:      domain.ModePinned,
	}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.Handler(a))
	defer ts.Close()

	// Point client.toml server_url at the test server.
	cc.ServerURL = ts.URL
	if _, err := hook.SaveClientConfig(quipuHome, cc); err != nil {
		t.Fatal(err)
	}

	// Run `quipu mcp stdio --harness claude-code` through cobra directly.
	root := NewRoot()
	in := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"make test-all"}}}` + "\n",
	)
	var mcpOut, mcpErr bytes.Buffer
	root.SetIn(in)
	root.SetOut(&mcpOut)
	root.SetErr(&mcpErr)
	root.SetArgs([]string{"--home", quipuHome, "mcp", "stdio", "--harness", "claude-code"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("quipu mcp stdio: %v\nstderr=%s", err, mcpErr.String())
	}
	if !strings.Contains(mcpOut.String(), "Use make test-all before opening a PR.") {
		t.Fatalf("mcp stdio did not return expected memory:\nstdout=%s\nstderr=%s", mcpOut.String(), mcpErr.String())
	}
}

func TestDoctorAndReportWarnWhenServerUnreachable(t *testing.T) {
	oldActive := queryServiceActive
	defer func() { queryServiceActive = oldActive }()

	userHome := t.TempDir()
	xdg := t.TempDir()
	quipuHome := filepath.Join(userHome, ".quipu")
	t.Setenv("HOME", userHome)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_LISTEN", "127.0.0.1:1") // guaranteed unreachable port

	if code, out, errOut := run(t, "--home", quipuHome, "init", "--non-interactive", "--provider", "none", "--extractor", "auto"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	if code, out, errOut := run(t, "--home", quipuHome, "install", "claude-code", "--server", "http://127.0.0.1:1"); code != 0 {
		t.Fatalf("install: %d %s %s", code, out, errOut)
	}

	// Run a real hook call while server is down: must fail open (exit 0) and write to hook.log.
	var hookOut bytes.Buffer
	rc := hook.Run(context.Background(), hook.Options{
		Harness: harness.ClaudeCode,
		Event:   "SessionStart",
		Stdin:   strings.NewReader(`{"session_id":"s-down","hook_event_name":"SessionStart","cwd":"/tmp"}`),
		Stdout:  &hookOut,
		Home:    quipuHome,
		Getenv:  func(string) string { return "" },
	})
	if rc != 0 || hookOut.Len() != 0 {
		t.Fatalf("hook should fail open silently: rc=%d out=%q", rc, hookOut.String())
	}

	// Simulate an installed but stopped user service.
	unitPath, err := servicePath("linux")
	if err == nil {
		_ = os.MkdirAll(filepath.Dir(unitPath), 0o755)
		_ = os.WriteFile(unitPath, []byte("[Unit]\n"), 0o644)
	}
	queryServiceActive = func(string) bool { return false }

	// 1. `quipu doctor` must warn prominently about service stopped, server unreachable, and hook connection errors.
	code, docOut, docErr := run(t, "--home", quipuHome, "doctor")
	if code != 0 {
		t.Fatalf("doctor: code=%d out=%s err=%s", code, docOut, docErr)
	}
	for _, want := range []string{
		"[warn] service",
		"[warn] server",
		"hooks cannot reach the server and will fail open",
		"[warn] hook",
		"could not reach the server",
	} {
		if !strings.Contains(docOut, want) {
			t.Errorf("doctor missing %q:\n%s", want, docOut)
		}
	}

	// 2. `quipu report usage` while server is down returns prominent error mentioning hooks cannot reach server.
	code, _, repErr := run(t, "--home", quipuHome, "report", "usage")
	if code == 0 {
		t.Fatal("report usage should fail when server is unreachable")
	}
	if !strings.Contains(repErr, "hooks cannot reach the server") || !strings.Contains(repErr, "hook connection error") {
		t.Errorf("report usage unreachable error not prominent:\n%s", repErr)
	}

	// 3. When server IS running again, `quipu report usage` still prominently warns at top of Markdown
	// about the recent hook unreachable errors in hook.log, and `quipu doctor` confirms service + hook connectivity!
	a := openTestApp(t, quipuHome)
	ts := httptest.NewServer(server.Handler(a))
	defer ts.Close()
	cc, _ := hook.LoadClientConfig(quipuHome)
	cc.ServerURL = ts.URL
	_, _ = hook.SaveClientConfig(quipuHome, cc)

	// Ensure hook.log timestamp is clearly within window.
	logEntry := time.Now().UTC().Format(time.RFC3339Nano) + " ERROR claude-code SessionStart: server unreachable (http://127.0.0.1:1): dial tcp 127.0.0.1:1: connect: connection refused\n"
	_ = os.WriteFile(filepath.Join(quipuHome, hook.LogFile), []byte(logEntry), 0o600)

	code, mdOut, mdErr := run(t, "--home", quipuHome, "report", "usage", "--server", ts.URL)
	if code != 0 {
		t.Fatalf("report usage running: %d out=%s err=%s", code, mdOut, mdErr)
	}
	if !strings.Contains(mdOut, "警告（hook 连不上服务端）") {
		t.Errorf("report usage markdown missing hook-unreachable warning:\n%s", mdOut)
	}

	// With service active and server running on configured listen URL, doctor shows [ok] service + [ok] server + [ok] api key!
	t.Setenv("QUIPU_LISTEN", strings.TrimPrefix(ts.URL, "http://"))
	_ = os.Remove(filepath.Join(quipuHome, hook.LogFile))
	queryServiceActive = func(string) bool { return true }
	code, okDoc, okErr := run(t, "--home", quipuHome, "doctor")
	if code != 0 {
		t.Fatalf("doctor ok: %d out=%s err=%s", code, okDoc, okErr)
	}
	for _, want := range []string{
		"[ok  ] service",
		"[ok  ] server",
		"[ok  ] api key",
		"hooks and stdio MCP can reach",
	} {
		if !strings.Contains(okDoc, want) {
			t.Errorf("doctor ok missing %q:\n%s", want, okDoc)
		}
	}
	if strings.Contains(okDoc, "export QUIPU_API_KEY") {
		t.Errorf("doctor ok should not ask to export QUIPU_API_KEY for stdio install:\n%s", okDoc)
	}

	// Verify manifest records stdio + command.
	ms := loadInstallManifests(quipuHome)
	if len(ms) != 1 || ms[0].MCPAuth != install.MCPAuthStdio || ms[0].HookMode != install.HookModeCommand {
		t.Fatalf("unexpected manifest: %+v", ms)
	}
}

// Sanity check that `quipu report usage --format json` still outputs valid JSON even when hook.log has unreachable errors.
func TestReportUsageJSONWithHookErrorsWritesWarningToStderr(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	if code, _, _ := run(t, "--home", home, "init", "--non-interactive", "--provider", "none"); code != 0 {
		t.Fatal("init failed")
	}
	a := openTestApp(t, home)
	ts := httptest.NewServer(server.Handler(a))
	defer ts.Close()
	p, _ := defaultUser(context.Background(), a, "")
	ag, err := a.Agents.Create(context.Background(), p, service.CreateAgentInput{Name: "rep-ag", Harness: "claude-code"})
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := a.Agents.CreateKey(context.Background(), p, ag.ID, service.CreateKeyInput{Name: "k"})
	if err != nil {
		t.Fatal(err)
	}
	logEntry := time.Now().UTC().Format(time.RFC3339Nano) + " ERROR claude-code Stop: server unreachable: dial tcp 127.0.0.1:7737: connect: connection refused\n"
	_ = os.WriteFile(filepath.Join(home, hook.LogFile), []byte(logEntry), 0o600)

	code, out, errOut := run(t, "--home", home, "report", "usage", "--format", "json", "--server", ts.URL, "--api-key", key)
	if code != 0 {
		t.Fatalf("report json: %d out=%s err=%s", code, out, errOut)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, out)
	}
	if !strings.Contains(errOut, "hooks could not reach the server") {
		t.Errorf("expected stderr warning for json format, got %q", errOut)
	}
}
