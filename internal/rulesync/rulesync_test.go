package rulesync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func TestApplyBlockPreservesOutsideBytesExactly(t *testing.T) {
	block := BeginMarker("01PROJ") + "\n\n## Facts\n\n- New rule. <!-- quipu:id=01A mode=pinned trust=human -->\n\n" + EndMarker

	cases := []struct {
		name   string
		orig   string
		prefix string
		suffix string
	}{
		{
			name:   "LF with trailing newline",
			orig:   "# CLAUDE.md\n\nIntro line.\n\n<!-- quipu:begin project=01PROJ — old -->\n- Old\n<!-- quipu:end -->\n\nFooter line.\n",
			prefix: "# CLAUDE.md\n\nIntro line.\n\n",
			suffix: "\n\nFooter line.\n",
		},
		{
			name:   "no trailing newline after end marker",
			orig:   "# Header\n<!-- quipu:begin project=01PROJ -->\nold\n<!-- quipu:end -->",
			prefix: "# Header\n",
			suffix: "",
		},
		{
			name:   "CRLF outside block preserved verbatim",
			orig:   "# Title\r\nKeep CRLF.\r\n\r\n<!-- quipu:begin project=01OLD -->\r\nold\r\n<!-- quipu:end -->\r\nTail\r\n",
			prefix: "# Title\r\nKeep CRLF.\r\n\r\n",
			suffix: "\r\nTail\r\n",
		},
		{
			name:   "block at very start of file with trailing spaces outside",
			orig:   "<!-- quipu:begin -->\nold\n<!-- quipu:end -->\nkeep trailing spaces   ",
			prefix: "",
			suffix: "\nkeep trailing spaces   ",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, err := ApplyBlock([]byte(tc.orig), block, true)
			if err != nil {
				t.Fatalf("ApplyBlock: %v", err)
			}
			if !changed {
				t.Fatalf("expected changed=true")
			}
			want := tc.prefix + block + tc.suffix
			if string(got) != want {
				t.Fatalf("mismatch:\ngot:  %q\nwant: %q", string(got), want)
			}
			if !bytes.HasPrefix(got, []byte(tc.prefix)) {
				t.Fatalf("prefix modified")
			}
			if !bytes.HasSuffix(got, []byte(tc.suffix)) {
				t.Fatalf("suffix modified")
			}
			// Second application is completely idempotent.
			got2, changed2, err := ApplyBlock(got, block, true)
			if err != nil || changed2 || !bytes.Equal(got, got2) {
				t.Fatalf("second apply not idempotent: err=%v changed=%v", err, changed2)
			}
		})
	}
}

func TestApplyBlockAppendAndMalformed(t *testing.T) {
	block := BeginMarker("01P") + "\n\n## Facts\n\n- A. <!-- quipu:id=01A mode=pinned trust=human -->\n\n" + EndMarker

	// Appending preserves original bytes as exact prefix.
	for _, orig := range []string{"", "# Rules", "# Rules\n", "# Rules\n\n"} {
		got, changed, err := ApplyBlock([]byte(orig), block, true)
		if err != nil || !changed {
			t.Fatalf("orig=%q: err=%v changed=%v", orig, err, changed)
		}
		if !bytes.HasPrefix(got, []byte(orig)) {
			t.Fatalf("orig=%q not preserved as prefix in %q", orig, string(got))
		}
		got2, changed2, err := ApplyBlock(got, block, true)
		if err != nil || changed2 || !bytes.Equal(got, got2) {
			t.Fatalf("orig=%q second apply not idempotent: err=%v changed=%v", orig, err, changed2)
		}
	}

	// No block + no memories => untouched.
	got, changed, err := ApplyBlock([]byte("# Rules\n"), BeginMarker("01P")+"\n"+EndMarker, false)
	if err != nil || changed || string(got) != "# Rules\n" {
		t.Fatalf("empty sync should not append block: changed=%v got=%q err=%v", changed, string(got), err)
	}

	// Existing block + no memories => clears block inside markers.
	withOld := "# Rules\n\n" + block + "\n"
	cleared, changed, err := ApplyBlock([]byte(withOld), BeginMarker("01P")+"\n"+EndMarker, false)
	if err != nil || !changed {
		t.Fatalf("expected existing block to be cleared: changed=%v err=%v", changed, err)
	}
	if want := "# Rules\n\n" + BeginMarker("01P") + "\n" + EndMarker + "\n"; string(cleared) != want {
		t.Fatalf("got %q, want %q", string(cleared), want)
	}

	// Malformed markers fail safely.
	for _, bad := range []string{
		"<!-- quipu:begin project=01P -->\nno end",
		"<!-- quipu:end -->\norphan",
		"<!-- quipu:begin -->\n<!-- quipu:begin -->\n<!-- quipu:end -->",
		"<!-- quipu:begin -->\n<!-- quipu:end -->\n<!-- quipu:begin -->\n<!-- quipu:end -->",
	} {
		if _, _, err := ApplyBlock([]byte(bad), block, true); err == nil {
			t.Errorf("expected error for malformed input %q", bad)
		}
	}
}

func TestRenderBlockDeterministicAndEscapesMarkers(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	mems := []*domain.Memory{
		{ID: "01C", Kind: domain.KindFact, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Second fact"},
		{ID: "01B", Kind: domain.KindProcedure, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Line one\nLine two\n<!-- quipu:end -->"},
		{ID: "01A", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Pinned fact"},
		{ID: "01D", Kind: domain.KindFact, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustAgent, Content: "Unconfirmed agent fact"},
		{ID: "01E", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Superseded", SupersededBy: []string{"01A"}},
		{ID: "01F", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Expired", ExpiresAt: ptrTime(now.Add(-time.Hour))},
		{ID: "01G", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Other repo", Scope: domain.Scope{Repos: []string{"github.com/org/other"}}},
	}
	inc, err := ParseInclude("")
	if err != nil {
		t.Fatal(err)
	}
	sel1 := SelectMemories(mems, inc, "github.com/org/app", now)
	// Reverse input order and ensure identical output.
	rev := make([]*domain.Memory, len(mems))
	for i := range mems {
		rev[len(mems)-1-i] = mems[i]
	}
	sel2 := SelectMemories(rev, inc, "github.com/org/app", now)
	b1, err := RenderBlock("01P", sel1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := RenderBlock("01P", sel2)
	if err != nil {
		t.Fatal(err)
	}
	if b1 != b2 {
		t.Fatalf("non-deterministic output:\n%s\n---\n%s", b1, b2)
	}
	// Check expected content & exclusions.
	for _, want := range []string{"Pinned fact", "Second fact", "Line one\n  Line two", "quipu:id=01A", "quipu:id=01B", "quipu:id=01C", "&lt;!-- quipu:end -->"} {
		if !strings.Contains(b1, want) {
			t.Errorf("missing %q in:\n%s", want, b1)
		}
	}
	for _, reject := range []string{"Unconfirmed agent fact", "Superseded", "Expired", "Other repo"} {
		if strings.Contains(b1, reject) {
			t.Errorf("should have excluded %q in:\n%s", reject, b1)
		}
	}
	// Embedded end marker must not break block detection or ID extraction.
	if _, _, found, err := FindBlock([]byte(b1 + "\n")); err != nil || !found {
		t.Fatalf("FindBlock failed on rendered block: found=%v err=%v", found, err)
	}
	ids := ExtractBlockMemoryIDs([]byte(b1))
	if !reflect.DeepEqual(ids, []string{"01A", "01C", "01B"}) {
		t.Fatalf("extracted IDs = %v, want [01A 01C 01B]", ids)
	}
}

func TestResolveProjectPersonalExclusion(t *testing.T) {
	wc := WorkContext{Repo: "git@github.com:acme/app.git", Cwd: "/src/app"}
	personalGlobal := ProjectAccess{
		Project: &domain.Project{ID: "01PERS", Name: "personal", Kind: domain.ProjectPersonal},
		Perms:   domain.PermAll,
	}
	personalBound := ProjectAccess{
		Project: &domain.Project{
			ID: "01PERSB", Name: "my-app", Kind: domain.ProjectPersonal,
			Bindings: []domain.Binding{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/app"}},
		},
		Perms: domain.PermAll,
	}
	teamBound := ProjectAccess{
		Project: &domain.Project{
			ID: "01TEAM", Name: "acme-app", Kind: domain.ProjectTeam,
			Bindings: []domain.Binding{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/app"}},
		},
		Perms: domain.PermRead,
	}

	// Team project wins cleanly even when personal projects are also present/bound.
	pa, _, err := ResolveProject([]ProjectAccess{personalGlobal, personalBound, teamBound}, wc, "", false)
	if err != nil || pa.Project.ID != "01TEAM" {
		t.Fatalf("expected team project, got pa=%+v err=%v", pa, err)
	}

	// Only global personal project: refused by default.
	if _, _, err := ResolveProject([]ProjectAccess{personalGlobal}, wc, "", false); !errors.Is(err, ErrPersonalExcluded) {
		t.Fatalf("expected ErrPersonalExcluded for global personal project, got %v", err)
	}

	// Only bound personal project: refused by default.
	if _, _, err := ResolveProject([]ProjectAccess{personalGlobal, personalBound}, wc, "", false); !errors.Is(err, ErrPersonalExcluded) {
		t.Fatalf("expected ErrPersonalExcluded for bound personal project, got %v", err)
	}

	// Explicit --project naming a personal project: still refused without allowPersonal.
	if _, _, err := ResolveProject([]ProjectAccess{personalBound}, wc, "01PERSB", false); !errors.Is(err, ErrPersonalExcluded) {
		t.Fatalf("expected ErrPersonalExcluded for explicit personal project, got %v", err)
	}

	// With allowPersonal=true: bound personal project is selected.
	pa, _, err = ResolveProject([]ProjectAccess{personalGlobal, personalBound}, wc, "", true)
	if err != nil || pa.Project.ID != "01PERSB" {
		t.Fatalf("expected bound personal project with allowPersonal, got pa=%+v err=%v", pa, err)
	}
}

func TestSyncEndToEndIdempotentCheckAndSecrets(t *testing.T) {
	teamProj := &domain.Project{
		ID: "01TEAM", Name: "widgets", Kind: domain.ProjectTeam,
		Bindings: []domain.Binding{{Type: domain.BindingGitRemote, Pattern: "github.com/acme/widgets"}},
	}
	personalProj := &domain.Project{ID: "01PERS", Name: "personal", Kind: domain.ProjectPersonal}

	var mems []*domain.Memory
	mems = []*domain.Memory{
		{ID: "01M1", ProjectID: "01TEAM", Kind: domain.KindProcedure, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Run make test before pushing."},
		{ID: "01M2", ProjectID: "01TEAM", Kind: domain.KindDecision, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustHuman, Content: "Use stdlib net/http."},
		{ID: "01M3", ProjectID: "01TEAM", Kind: domain.KindNote, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustAgent, Content: "Unconfirmed note."},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer qp_test" {
			http.Error(w, `{"error":{"code":"unauthenticated","message":"bad key"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/projects":
			json.NewEncoder(w).Encode(map[string]any{
				"items": []ProjectAccess{
					{Project: personalProj, Perms: domain.PermAll},
					{Project: teamProj, Perms: domain.PermRead},
				},
			})
		case "/v1/projects/01TEAM/memories":
			// Simulate two-page pagination.
			if r.URL.Query().Get("cursor") == "" && len(mems) > 1 {
				json.NewEncoder(w).Encode(map[string]any{"items": mems[:1], "next_cursor": "p2"})
				return
			}
			if r.URL.Query().Get("cursor") == "p2" {
				json.NewEncoder(w).Encode(map[string]any{"items": mems[1:]})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"items": mems})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:acme/widgets.git\n"), 0o644)

	client := &Client{BaseURL: srv.URL, APIKey: "qp_test"}

	// No CLAUDE.md or AGENTS.md yet: refuses to create without --file.
	if _, err := Sync(context.Background(), client, Options{Dir: repo}); err == nil || !strings.Contains(err.Error(), "--file") {
		t.Fatalf("expected --file prompt when no default files exist, got %v", err)
	}

	// Create both CLAUDE.md and AGENTS.md; both should be updated.
	claudePath := filepath.Join(repo, "CLAUDE.md")
	agentsPath := filepath.Join(repo, "AGENTS.md")
	os.WriteFile(claudePath, []byte("# Claude Rules\n"), 0o644)
	os.WriteFile(agentsPath, []byte("# Agent Rules\n"), 0o644)

	// --check reports outdated without modifying files.
	repCheck, err := Sync(context.Background(), client, Options{Dir: repo, Check: true})
	if err != nil || !repCheck.Outdated || len(repCheck.Files) != 2 {
		t.Fatalf("check before sync: rep=%+v err=%v", repCheck, err)
	}
	if b, _ := os.ReadFile(claudePath); string(b) != "# Claude Rules\n" {
		t.Fatalf("--check modified file: %q", string(b))
	}

	// Real sync updates both files.
	rep, err := Sync(context.Background(), client, Options{Dir: repo})
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if rep.ProjectID != "01TEAM" || rep.MemoryCount != 2 || len(rep.Files) != 2 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	for _, fr := range rep.Files {
		if fr.Status != StatusUpdated || !fr.Changed {
			t.Fatalf("expected updated: %+v", fr)
		}
	}
	gotClaude, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(gotClaude), "Run make test before pushing.") ||
		!strings.Contains(string(gotClaude), "Use stdlib net/http.") ||
		strings.Contains(string(gotClaude), "Unconfirmed note.") {
		t.Fatalf("unexpected CLAUDE.md:\n%s", string(gotClaude))
	}

	// Set mtime in the past, then run Sync a second time: mtime MUST NOT change!
	past := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(claudePath, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(agentsPath, past, past); err != nil {
		t.Fatal(err)
	}
	rep2, err := Sync(context.Background(), client, Options{Dir: repo})
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	for _, fr := range rep2.Files {
		if fr.Status != StatusUnchanged || fr.Changed {
			t.Fatalf("second sync should be unchanged: %+v", fr)
		}
	}
	if st, _ := os.Stat(claudePath); !st.ModTime().Equal(past) {
		t.Fatalf("mtime changed on idempotent run: got %v, want %v", st.ModTime(), past)
	}
	// --check now succeeds with Outdated=false.
	repCheck2, err := Sync(context.Background(), client, Options{Dir: repo, Check: true})
	if err != nil || repCheck2.Outdated {
		t.Fatalf("check after sync should pass: rep=%+v err=%v", repCheck2, err)
	}

	// Secret detection refuses to write and leaves existing files untouched.
	secretVal := "ghp_" + strings.Repeat("Ab1x", 9)
	mems = append(mems, &domain.Memory{
		ID: "01MSEC", ProjectID: "01TEAM", Kind: domain.KindFact, Mode: domain.ModePinned, Status: domain.StatusActive, Trust: domain.TrustHuman,
		Content: "Deploy token is " + secretVal,
	})
	_, err = Sync(context.Background(), client, Options{Dir: repo})
	var secErr *SecretError
	if !errors.As(err, &secErr) {
		t.Fatalf("expected SecretError, got %v", err)
	}
	if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("SecretError must not echo the raw secret value: %v", err)
	}
	if !strings.Contains(err.Error(), "01MSEC") || !strings.Contains(err.Error(), "github_token") {
		t.Fatalf("SecretError should report memory id and type: %v", err)
	}
	if after, _ := os.ReadFile(claudePath); !bytes.Equal(after, gotClaude) {
		t.Fatalf("file was modified despite secret rejection")
	}
}

func TestReadRepoRuleMemoryIDs(t *testing.T) {
	dir := t.TempDir()
	// Outside-block comment must be ignored; inside-block comments extracted.
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(
		"- Hand-written note <!-- quipu:id=01OUTSIDE -->\n"+
			BeginMarker("01P")+"\n"+
			"- Rule 1 <!-- quipu:id=01B mode=pinned trust=human -->\n"+
			"- Rule 2 <!-- quipu:id=01A mode=auto trust=human -->\n"+
			EndMarker+"\n",
	), 0o644)
	os.MkdirAll(filepath.Join(dir, ".cursor", "rules"), 0o755)
	os.WriteFile(filepath.Join(dir, ".cursor", "rules", "quipu.mdc"), []byte(
		BeginMarker("01P")+"\n"+
			"- Rule 3 <!-- quipu:id=01C mode=pinned trust=human -->\n"+
			"- Dup 1 <!-- quipu:id=01B mode=pinned trust=human -->\n"+
			EndMarker+"\n",
	), 0o644)

	got := ReadRepoRuleMemoryIDs(dir, dir)
	want := []string{"01A", "01B", "01C"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadRepoRuleMemoryIDs = %v, want %v", got, want)
	}

	// Missing directory returns nil without error.
	if empty := ReadRepoRuleMemoryIDs(filepath.Join(dir, "nonexistent")); len(empty) != 0 {
		t.Fatalf("expected nil for missing dir, got %v", empty)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestProjectAccessIgnoresUnknownPerms(t *testing.T) {
	var pa ProjectAccess
	if err := json.Unmarshal([]byte(`{"project":{"id":"01P","name":"p"},"perms":["read","teleport","write"],"can_manage":true}`), &pa); err != nil {
		t.Fatal(err)
	}
	if pa.Perms != domain.PermRead|domain.PermWrite || !pa.CanManage || pa.Project == nil || pa.Project.ID != "01P" {
		t.Fatalf("decoded = %+v", pa)
	}
}
