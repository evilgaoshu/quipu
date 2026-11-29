package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestInitAgentDoctorFlow(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	// Point the server check at a closed port so doctor does not find a real server.
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	code, out, errOut := run(t, "--home", home, "init", "--username", "tester")
	if code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	for _, want := range []string{"Admin user:     tester (created)", "personal", "(created)"} {
		if !strings.Contains(out, want) {
			t.Errorf("init output missing %q:\n%s", want, out)
		}
	}
	if st, err := os.Stat(filepath.Join(home, "config.toml")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("config.toml: %v %v", st, err)
	}
	if st, err := os.Stat(home); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("home: %v %v", st, err)
	}
	code, out, _ = run(t, "--home", home, "init")
	if code != 0 || !strings.Contains(out, "tester (exists)") {
		t.Errorf("second init: %d %s", code, out)
	}

	code, out, errOut = run(t, "--home", home, "agent", "create", "test", "--harness", "claude-code", "--json")
	if code != 0 {
		t.Fatalf("agent create: %d %s %s", code, out, errOut)
	}
	var created struct {
		APIKey string `json:"api_key"`
		Grants []struct {
			Project string   `json:"project"`
			Perms   []string `json:"perms"`
		} `json:"grants"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.HasPrefix(created.APIKey, "qp_") || len(created.Grants) != 1 || created.Grants[0].Project != "personal" ||
		strings.Join(created.Grants[0].Perms, ",") != "read,inject,write,update" {
		t.Errorf("created = %+v", created)
	}

	code, out, _ = run(t, "--home", home, "agent", "create", "ci", "--perms", "read")
	if code != 0 || !strings.Contains(out, "API key (shown only once") || !strings.Contains(out, "personal -> read") {
		t.Errorf("agent create (text): %d %s", code, out)
	}
	code, _, errOut = run(t, "--home", home, "agent", "create", "test")
	if code == 0 || !strings.Contains(errOut, "already exists") {
		t.Errorf("duplicate agent: %d %s", code, errOut)
	}

	code, out, _ = run(t, "--home", home, "agent", "list")
	if code != 0 || !strings.Contains(out, "test") || !strings.Contains(out, "claude-code") ||
		!strings.Contains(out, "personal:read,inject,write,update") || strings.Contains(out, created.APIKey) {
		t.Errorf("agent list: %d %s", code, out)
	}

	code, out, _ = run(t, "--home", home, "agent", "grant", "ci", "personal", "read,inject")
	if code != 0 || !strings.Contains(out, "read,inject") {
		t.Errorf("agent grant: %d %s", code, out)
	}

	code, out, _ = run(t, "--home", home, "doctor")
	if code != 0 || !strings.Contains(out, "0 failure(s)") || !strings.Contains(out, "keyword (FTS5) search only") {
		t.Errorf("doctor: %d\n%s", code, out)
	}
}

func TestCommandsWithoutInit(t *testing.T) {
	home := filepath.Join(t.TempDir(), "empty")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")
	code, _, errOut := run(t, "--home", home, "agent", "list")
	if code == 0 || !strings.Contains(errOut, "quipu init") {
		t.Errorf("agent list before init: %d %s", code, errOut)
	}
	code, out, _ := run(t, "--home", home, "doctor")
	if code != 1 || !strings.Contains(out, "FAIL") {
		t.Errorf("doctor before init: %d %s", code, out)
	}
}

func TestVersionAndPlaceholders(t *testing.T) {
	code, out, _ := run(t, "version")
	if code != 0 || !strings.HasPrefix(out, "quipu ") {
		t.Errorf("version: %d %s", code, out)
	}
	code, out, _ = run(t, "version", "--json")
	if code != 0 || !strings.Contains(out, `"version"`) {
		t.Errorf("version --json: %d %s", code, out)
	}
	for _, c := range []string{"import", "export"} {
		code, _, errOut := run(t, c, "x")
		if code != 2 || !strings.Contains(errOut, "not implemented") {
			t.Errorf("%s: %d %s", c, code, errOut)
		}
	}
	// hook fails open: exit 0 and no output even for an unknown harness.
	if code, out, _ := run(t, "hook", "x"); code != 0 || out != "" {
		t.Errorf("hook x: %d %q", code, out)
	}
	if code, _, errOut := run(t, "install", "x"); code != 1 || !strings.Contains(errOut, "unknown harness") {
		t.Errorf("install x: %d %s", code, errOut)
	}
}
