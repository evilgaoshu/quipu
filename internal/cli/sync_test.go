package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/rulesync"
)

func TestSyncRulesCLIWithRemoteProfile(t *testing.T) {
	teamProj := &domain.Project{
		ID: "01TEAM", Name: "demo", Kind: domain.ProjectTeam,
		Bindings: []domain.Binding{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/demo"}},
	}
	personalProj := &domain.Project{ID: "01PERS", Name: "personal", Kind: domain.ProjectPersonal}
	mems := []*domain.Memory{
		{ID: "01M1", ProjectID: "01TEAM", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Always run gofmt."},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer qp_remote_profile_key" {
			http.Error(w, `{"error":{"code":"unauthenticated","message":"unauthorized"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/projects":
			json.NewEncoder(w).Encode(map[string]any{
				"items": []rulesync.ProjectAccess{
					{Project: personalProj, Perms: domain.PermAll},
					{Project: teamProj, Perms: domain.PermRead},
				},
			})
		case "/v1/projects/01TEAM/memories":
			json.NewEncoder(w).Encode(map[string]any{"items": mems})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Empty Quipu home with ONLY client.toml (no local SQLite DB!).
	home := t.TempDir()
	_, err := hook.SaveClientConfig(home, &hook.ClientConfig{
		Profile: "team",
		Profiles: map[string]*hook.Profile{
			"team": {ServerURL: srv.URL, APIKey: "qp_remote_profile_key"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/acme/demo.git\n"), 0o644)
	claudePath := filepath.Join(repo, "CLAUDE.md")
	os.WriteFile(claudePath, []byte("# Demo\n"), 0o644)

	run := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--home", home, "sync", "rules", "--dir", repo}, args...)
		code := Execute(context.Background(), full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// --check before sync exits 1 with valid JSON.
	code, stdout, _ := run("--check", "--json")
	if code != 1 {
		t.Fatalf("--check before sync: code=%d stdout=%s", code, stdout)
	}
	var rep rulesync.Report
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil || !rep.Outdated {
		t.Fatalf("bad JSON report: err=%v rep=%+v", err, rep)
	}

	// Real sync exits 0 and writes CLAUDE.md.
	code, stdout, stderr := run()
	if code != 0 {
		t.Fatalf("sync failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	data, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(data), "Always run gofmt.") || !strings.Contains(string(data), "<!-- quipu:begin project=01TEAM") {
		t.Fatalf("unexpected CLAUDE.md:\n%s", string(data))
	}

	// Second sync + --check exits 0.
	code, stdout, stderr = run("--check")
	if code != 0 {
		t.Fatalf("--check after sync failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}
