package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateSkillName(t *testing.T) {
	valid := []string{"review", "my-skill", "skill_v2.1", "frontend/deploy", "plugin:skill-name", "a/b:c"}
	for _, name := range valid {
		if !ValidateSkillName(name) {
			t.Errorf("ValidateSkillName(%q) = false, want true", name)
		}
	}
	invalid := []string{
		"",
		"../etc/passwd",
		"foo/../bar",
		"/etc/passwd",
		"foo//bar",
		"foo::bar",
		"foo/:bar",
		"foo:/bar",
		"foo\\bar",
		"foo bar",
		"foo\x00bar",
		".hidden",
		"trailing.",
		"trailing/",
		":leading",
		"trailing:",
		strings.Repeat("a", maxSkillNameLen+1),
	}
	for _, name := range invalid {
		if ValidateSkillName(name) {
			t.Errorf("ValidateSkillName(%q) = true, want false", name)
		}
	}
}

func TestParseClaudeSkillEvents(t *testing.T) {
	// Agent trigger: Skill tool_use leaves the message stream unchanged and emits a SkillEvent.
	agentLine := []byte(`{"type":"assistant","timestamp":"2026-12-22T10:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Using skill."},{"type":"tool_use","id":"t1","name":"Skill","input":{"skill":"review-pr","args":"123 --strict"}}]}}`)
	msgs, skills := ParseLineEventsWithOptions(ClaudeCode, agentLine, ParseOptions{})
	if len(msgs) != 2 || msgs[0].Role != "assistant" || msgs[1].Role != "tool" || !strings.Contains(msgs[1].Content, "[tool Skill]") {
		t.Fatalf("unexpected messages: %+v", msgs)
	}
	if len(skills) != 1 || skills[0].Name != "review-pr" || skills[0].Trigger != "agent" || skills[0].Args != "123 --strict" || skills[0].At != "2026-12-22T10:00:00Z" {
		t.Fatalf("unexpected agent skill: %+v", skills)
	}

	// User trigger (string content): message stream remains empty, SkillEvent emitted.
	userLine := []byte(`{"type":"user","timestamp":"2026-12-22T10:01:00Z","message":{"role":"user","content":"<command-name>/deploy</command-name>\n<command-message>deploy</command-message>\n<command-args>staging --dry-run</command-args>"}}`)
	msgs, skills = ParseLineEventsWithOptions(ClaudeCode, userLine, ParseOptions{})
	if len(msgs) != 0 {
		t.Fatalf("command echo should stay out of messages: %+v", msgs)
	}
	if len(skills) != 1 || skills[0].Name != "deploy" || skills[0].Trigger != "user" || skills[0].Args != "staging --dry-run" {
		t.Fatalf("unexpected user skill: %+v", skills)
	}

	// User trigger (text block content).
	blockLine := []byte(`{"type":"user","timestamp":"2026-12-22T10:02:00Z","message":{"role":"user","content":[{"type":"text","text":"<command-name>/frontend:lint</command-name>\n<command-args>src/</command-args>"}]}}`)
	msgs, skills = ParseLineEventsWithOptions(ClaudeCode, blockLine, ParseOptions{})
	if len(msgs) != 0 || len(skills) != 1 || skills[0].Name != "frontend:lint" || skills[0].Args != "src/" {
		t.Fatalf("block user skill: msgs=%+v skills=%+v", msgs, skills)
	}

	// Meta lines, local-command-stdout, caveats, and path traversal names emit nothing.
	for _, line := range []string{
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"<command-name>/deploy</command-name>"}}`,
		`{"type":"user","message":{"role":"user","content":"<local-command-stdout>Cleared</local-command-stdout>"}}`,
		`{"type":"user","message":{"role":"user","content":"Caveat: The messages below were generated"}}`,
		`{"type":"user","message":{"role":"user","content":"<command-name>/../../etc/passwd</command-name>"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Skill","input":{"skill":"../secret"}}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":"<command-name>/deploy</command-name>"}}`,
	} {
		_, sks := ParseLineEventsWithOptions(ClaudeCode, []byte(line), ParseOptions{})
		if len(sks) != 0 {
			t.Errorf("line %s emitted unexpected skills: %+v", line, sks)
		}
	}

	// ReadTranscript preserves Skills across lines while keeping TranscriptStats message-scoped.
	dir := t.TempDir()
	p := filepath.Join(dir, "session.jsonl")
	content := string(agentLine) + "\n" + string(userLine) + "\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	rr, err := ReadTranscript(ClaudeCode, p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Messages) != 2 || len(rr.Skills) != 2 {
		t.Fatalf("ReadTranscript: msgs=%d skills=%d", len(rr.Messages), len(rr.Skills))
	}
	if rr.Stats.LinesRead != 2 || rr.Stats.MessagesParsed != 2 || rr.Stats.LinesSkipped != 1 {
		t.Fatalf("ReadTranscript stats changed unexpectedly: %+v", rr.Stats)
	}

	// Codex fixture produces no skill events.
	codexRR, err := ReadTranscript(Codex, filepath.Join("testdata", "codex_0.173.0.jsonl"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(codexRR.Skills) != 0 {
		t.Fatalf("expected no codex skills, got %+v", codexRR.Skills)
	}
}

func TestLookupSkillFile(t *testing.T) {
	repo := t.TempDir()
	home := t.TempDir()

	writeFile := func(path, body string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		return hex.EncodeToString(sum[:])
	}

	projSkillHash := writeFile(filepath.Join(repo, ".claude", "skills", "deploy", "SKILL.md"), "# project deploy")
	_ = writeFile(filepath.Join(home, ".claude", "skills", "deploy", "SKILL.md"), "# user deploy")
	userCmdHash := writeFile(filepath.Join(home, ".claude", "commands", "frontend", "lint.md"), "# lint cmd")

	// Project skill takes precedence over user skill.
	if h, ok := LookupSkillFile(ClaudeCode, repo, repo, home, "deploy"); !ok || h != projSkillHash {
		t.Fatalf("deploy: got (%q, %v), want (%q, true)", h, ok, projSkillHash)
	}
	// Colon-separated command resolves in user .claude/commands.
	if h, ok := LookupSkillFile(ClaudeCode, repo, repo, home, "frontend:lint"); !ok || h != userCmdHash {
		t.Fatalf("frontend:lint: got (%q, %v), want (%q, true)", h, ok, userCmdHash)
	}
	// Missing skill (built-ins like clear/model) returns not found.
	if h, ok := LookupSkillFile(ClaudeCode, repo, repo, home, "clear"); ok || h != "" {
		t.Fatalf("clear: got (%q, %v), want (\"\", false)", h, ok)
	}
	// Traversal attempt is rejected.
	_ = writeFile(filepath.Join(repo, "secret.md"), "nope")
	if h, ok := LookupSkillFile(ClaudeCode, repo, repo, home, "../secret"); ok || h != "" {
		t.Fatalf("traversal: got (%q, %v), want (\"\", false)", h, ok)
	}
	// Oversized file counts as found with empty hash.
	bigPath := filepath.Join(repo, ".claude", "skills", "huge", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(bigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigPath, make([]byte, maxSkillFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, ok := LookupSkillFile(ClaudeCode, repo, repo, home, "huge"); !ok || h != "" {
		t.Fatalf("huge: got (%q, %v), want (\"\", true)", h, ok)
	}
	// Non-Claude harness returns not found.
	if h, ok := LookupSkillFile(Codex, repo, repo, home, "deploy"); ok || h != "" {
		t.Fatalf("codex: got (%q, %v), want (\"\", false)", h, ok)
	}
}

func TestSkillArgsAreNotTruncatedBeforeRedaction(t *testing.T) {
	args := strings.Repeat("x", MaxSkillArgsChars+50)
	line := `{"type":"user","message":{"role":"user","content":"<command-name>/deploy</command-name>\n<command-args>` + args + `</command-args>"}}`
	_, skills := ParseLineEventsWithOptions(ClaudeCode, []byte(line), ParseOptions{})
	if len(skills) != 1 || skills[0].Args != args {
		t.Fatalf("parser must return full args for the caller to redact first, got %d skills", len(skills))
	}
}

func TestCommandOutputQuotingTagsIsNotASkill(t *testing.T) {
	line := `{"type":"user","message":{"role":"user","content":"<local-command-stdout><command-name>/deploy</command-name></local-command-stdout>"}}`
	if msgs, skills := ParseLineEventsWithOptions(ClaudeCode, []byte(line), ParseOptions{}); len(msgs) != 0 || len(skills) != 0 {
		t.Fatalf("msgs = %+v, skills = %+v", msgs, skills)
	}
}
