package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

func TestHookClientResolvesAndRedactsSkills(t *testing.T) {
	srv := newFake(t)
	home := t.TempDir()
	fakeUserHome := t.TempDir()
	repo := t.TempDir()

	// Create one project skill and one user command; leave "clear" and "plugin:remote" absent.
	skillBody := "# deploy skill\nrun deploy"
	if err := os.MkdirAll(filepath.Join(repo, ".claude", "skills", "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".claude", "skills", "deploy", "SKILL.md"), []byte(skillBody), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(skillBody))
	wantHash := hex.EncodeToString(sum[:])

	secretTok := "ghp_" + strings.Repeat("Ab1x", 9)
	tpath := filepath.Join(repo, "t.jsonl")
	lines := []string{
		`{"type":"user","timestamp":"2026-12-22T10:00:00Z","message":{"role":"user","content":"<command-name>/clear</command-name>"}}`,
		`{"type":"user","timestamp":"2026-12-22T10:00:01Z","message":{"role":"user","content":"<command-name>/model</command-name>\n<command-args>sonnet</command-args>"}}`,
		`{"type":"user","timestamp":"2026-12-22T10:00:02Z","message":{"role":"user","content":"<command-name>/deploy</command-name>\n<command-args>token=` + secretTok + `</command-args>"}}`,
		`{"type":"assistant","timestamp":"2026-12-22T10:00:03Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Skill","input":{"skill":"plugin:remote","args":"key=AKIAFAKEEXAMPLE12345"}}]}}`,
	}
	if err := os.WriteFile(tpath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	getenv := env(map[string]string{
		"QUIPU_URL":     srv.URL,
		"QUIPU_API_KEY": "qp_test",
		"HOME":          fakeUserHome,
	})
	runHook(t, home, getenv, "Stop", map[string]any{
		"session_id":      "skill-sess",
		"cwd":             repo,
		"hook_event_name": "Stop",
		"transcript_path": tpath,
	})

	var info harness.ClientInfo
	if err := json.Unmarshal(srv.body(0)["quipu"], &info); err != nil {
		t.Fatal(err)
	}
	// Built-in /clear and /model are dropped; local /deploy and agent Skill remain.
	if len(info.Skills) != 2 {
		t.Fatalf("skills = %+v, want 2", info.Skills)
	}
	if info.Skills[0].Name != "deploy" || info.Skills[0].Trigger != "user" || info.Skills[0].SnapshotHash != wantHash ||
		strings.Contains(info.Skills[0].Args, "ghp_") || !strings.Contains(info.Skills[0].Args, "[REDACTED:github_token]") {
		t.Fatalf("user skill: %+v", info.Skills[0])
	}
	if info.Skills[1].Name != "plugin:remote" || info.Skills[1].Trigger != "agent" || info.Skills[1].SnapshotHash != "" ||
		strings.Contains(info.Skills[1].Args, "AKIA") {
		t.Fatalf("agent skill: %+v", info.Skills[1])
	}
	if len(info.Redactions) == 0 {
		t.Fatalf("expected redaction types recorded: %+v", info)
	}
}

// A secret that straddles the argument cap must be redacted before the cut.
func TestHookClientRedactsSkillArgsBeforeTruncating(t *testing.T) {
	srv := newFake(t)
	home, repo := t.TempDir(), t.TempDir()
	const password = "S3cretPassw0rdValue99"
	head := "postgres://admin:" + password
	args := strings.Repeat("x", harness.MaxSkillArgsChars-len(head)-1) + " " + head + "@db.internal:5432/app tail"
	tpath := filepath.Join(repo, "t.jsonl")
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Skill","input":{"skill":"deploy","args":"` + args + `"}}]}}`
	if err := os.WriteFile(tpath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHook(t, home, env(map[string]string{"QUIPU_URL": srv.URL, "QUIPU_API_KEY": "qp_test", "HOME": t.TempDir()}), "Stop", map[string]any{
		"session_id": "s", "cwd": repo, "hook_event_name": "Stop", "transcript_path": tpath,
	})
	var info harness.ClientInfo
	if err := json.Unmarshal(srv.body(0)["quipu"], &info); err != nil {
		t.Fatal(err)
	}
	if len(info.Skills) != 1 {
		t.Fatalf("skills = %+v", info.Skills)
	}
	got := info.Skills[0].Args
	if strings.Contains(got, password) || len([]rune(got)) > harness.MaxSkillArgsChars {
		t.Fatalf("args len %d, tail %q", len([]rune(got)), got[max(0, len(got)-80):])
	}
}

func TestCleanSkillArgsBoundsWorkWithoutLeaking(t *testing.T) {
	const password = "S3cretPassw0rdValue99"
	url := "postgres://admin:" + password + "@db.internal:5432/app "
	start := time.Now()
	for _, in := range []string{
		strings.Repeat(url, 40000), // about 2 MB of secrets
		strings.Repeat("字", 700000),
		// Everything before the size limit collapses into one marker, so the
		// secret cut by that limit ends up near the start.
		"-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("QUJD\n", 13090) + "-----END RSA PRIVATE KEY-----\n" + strings.Repeat(url, 10),
	} {
		got, _ := harness.CleanSkillArgs(in, secrets.Redact)
		if strings.Contains(got, password[:8]) || len([]rune(got)) > harness.MaxSkillArgsChars || !utf8.ValidString(got) {
			t.Fatalf("len %d, start %q", len([]rune(got)), got[:min(len(got), 200)])
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// Text that collapses to just over the stored length must not keep a secret
// that the size limit cut in half.
func TestCleanSkillArgsDropsCutEdge(t *testing.T) {
	const password = "S3cretPassw0rdValue99"
	const limit = 64 << 10
	head := "postgres://admin:" + password
	begin, end := "-----BEGIN RSA PRIVATE KEY-----\n", "-----END RSA PRIVATE KEY-----\n"
	for filler := harness.MaxSkillArgsChars - 80; filler <= harness.MaxSkillArgsChars+40; filler += 5 {
		// The input reaches the limit right after the password.
		key := limit - len(begin) - len(end) - filler - len(head)
		in := begin + strings.Repeat("A", key) + end + strings.Repeat("x", filler-1) + " " + head + "@db.internal/app"
		if got, _ := harness.CleanSkillArgs(in, secrets.Redact); strings.Contains(got, password[:6]) {
			t.Fatalf("filler %d kept %q", filler, got[len(got)-60:])
		}
	}
}
