package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateHeadTail(t *testing.T) {
	t.Run("short unchanged", func(t *testing.T) {
		s := strings.Repeat("a", MaxToolChars)
		if got := truncateHeadTail(s, ToolHeadChars, ToolTailChars); got != s {
			t.Fatalf("expected exact-limit string unchanged, got len=%d", utf8.RuneCountInString(got))
		}
	})

	t.Run("one rune over limit", func(t *testing.T) {
		s := strings.Repeat("a", ToolHeadChars) + "X" + strings.Repeat("b", ToolTailChars)
		got := truncateHeadTail(s, ToolHeadChars, ToolTailChars)
		want := strings.Repeat("a", ToolHeadChars) + "\n…[omitted 1 chars]…\n" + strings.Repeat("b", ToolTailChars)
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("preserves head and trailing error", func(t *testing.T) {
		head := "[tool result] running go test ./...\n"
		middle := strings.Repeat("ok  github.com/example/pkg/sub\t0.012s\n", 80)
		tail := "\n--- FAIL: TestSQLiteBusy (0.04s)\npanic: database is locked (SQLITE_BUSY)\nFAIL\n"
		full := head + middle + tail
		got := truncateHeadTail(full, ToolHeadChars, ToolTailChars)

		if !strings.HasPrefix(got, head) {
			t.Fatalf("head prefix missing: %q", got[:min(len(got), 80)])
		}
		if !strings.HasSuffix(got, tail) {
			t.Fatalf("trailing error missing: %q", got[max(0, len(got)-120):])
		}
		wantOmitted := utf8.RuneCountInString(full) - ToolHeadChars - ToolTailChars
		wantMarker := fmt.Sprintf("\n…[omitted %d chars]…\n", wantOmitted)
		if !strings.Contains(got, wantMarker) {
			t.Fatalf("missing omitted marker %q in %q", wantMarker, got)
		}
	})

	t.Run("multibyte UTF-8 safe", func(t *testing.T) {
		s := strings.Repeat("中", 250) + strings.Repeat("错", 500)
		got := truncateHeadTail(s, ToolHeadChars, ToolTailChars)
		if !utf8.ValidString(got) {
			t.Fatalf("output is not valid UTF-8")
		}
		want := strings.Repeat("中", ToolHeadChars) + "\n…[omitted 150 chars]…\n" + strings.Repeat("错", ToolTailChars)
		if got != want {
			t.Fatalf("UTF-8 head+tail mismatch:\ngot  %q\nwant %q", got, want)
		}
	})
}

func TestParseLineToolTruncationModes(t *testing.T) {
	body := "HEADER_START " + strings.Repeat("filler ", 300) + "Traceback: KeyError: missing_token"
	payload, err := json.Marshal(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": "t1", "content": body},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Default (ParseLine / ToolTruncateHeadTail) preserves both head and trailing Traceback.
	ht := ParseLine(ClaudeCode, payload)
	if len(ht) != 1 {
		t.Fatalf("expected 1 message, got %d", len(ht))
	}
	if !strings.Contains(ht[0].Content, "HEADER_START") {
		t.Fatalf("head-tail dropped header: %q", ht[0].Content)
	}
	if !strings.Contains(ht[0].Content, "Traceback: KeyError: missing_token") {
		t.Fatalf("head-tail dropped trailing error: %q", ht[0].Content)
	}
	if !strings.Contains(ht[0].Content, "…[omitted ") {
		t.Fatalf("head-tail missing omitted count marker: %q", ht[0].Content)
	}

	// Legacy ToolTruncateHeadOnly drops the trailing Traceback.
	ho := ParseLineWithOptions(ClaudeCode, payload, ParseOptions{ToolTruncation: ToolTruncateHeadOnly})
	if len(ho) != 1 {
		t.Fatalf("expected 1 message, got %d", len(ho))
	}
	if strings.Contains(ho[0].Content, "Traceback: KeyError: missing_token") {
		t.Fatalf("head-only unexpectedly preserved trailing error")
	}
	if !strings.HasSuffix(ho[0].Content, " …[truncated]") {
		t.Fatalf("head-only missing legacy suffix: %q", ho[0].Content)
	}

	// ToolTruncateNone preserves the full body without truncation.
	raw := ParseLineWithOptions(ClaudeCode, payload, ParseOptions{ToolTruncation: ToolTruncateNone})
	if len(raw) != 1 {
		t.Fatalf("expected 1 message, got %d", len(raw))
	}
	if raw[0].Content != "[tool result] "+body {
		t.Fatalf("untruncated content mismatch: len=%d want=%d", len(raw[0].Content), len("[tool result] "+body))
	}

	// Non-tool messages still use MaxMessageChars head truncation regardless of ToolTruncation.
	longUser := strings.Repeat("u", MaxMessageChars+500)
	userLine, _ := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": longUser},
	})
	uMsgs := ParseLineWithOptions(ClaudeCode, userLine, ParseOptions{ToolTruncation: ToolTruncateNone})
	if len(uMsgs) != 1 || !strings.HasSuffix(uMsgs[0].Content, " …[truncated]") {
		t.Fatalf("non-tool message should still use MaxMessageChars truncation: %+v", uMsgs)
	}
}

func TestReadTranscriptWithOptionsCodex(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "codex.jsonl")
	outPayload, _ := json.Marshal(map[string]any{
		"output":   "compile start\n" + strings.Repeat("line\n", 300) + "fatal error: concurrent map writes\n",
		"metadata": map[string]any{},
	})
	line, _ := json.Marshal(map[string]any{
		"timestamp": "2026-12-01T10:00:00Z",
		"type":      "response_item",
		"payload": map[string]any{
			"type":   "function_call_output",
			"output": string(outPayload),
		},
	})
	if err := os.WriteFile(p, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	rrHT, err := ReadTranscript(Codex, p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rrHT.Messages) != 1 || !strings.Contains(rrHT.Messages[0].Content, "fatal error: concurrent map writes") {
		t.Fatalf("codex head-tail lost trailing fatal error: %+v", rrHT.Messages)
	}

	rrHO, err := ReadTranscriptWithOptions(Codex, p, 0, ParseOptions{ToolTruncation: ToolTruncateHeadOnly})
	if err != nil {
		t.Fatal(err)
	}
	if len(rrHO.Messages) != 1 || strings.Contains(rrHO.Messages[0].Content, "fatal error: concurrent map writes") {
		t.Fatalf("codex head-only should not include trailing fatal error: %+v", rrHO.Messages)
	}
}

func TestReadTranscriptStats(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude.jsonl")
	lines := []string{
		`{"type":"queue-operation","operation":"enqueue"}`,
		`{"type":"user","message":{"role":"user","content":"Hello Quipu"}}`,
		`{"type":"assistant","isMeta":true,"message":{"role":"assistant","content":"meta"}}`,
		`{"type":"attachment","attachment":{"type":"hook"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Hi"},{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
		`not-valid-json`,
		``,
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rr, err := ReadTranscript(ClaudeCode, p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rr.Stats.LinesRead != 6 {
		t.Fatalf("LinesRead = %d, want 6", rr.Stats.LinesRead)
	}
	if rr.Stats.MessagesParsed != 3 {
		t.Fatalf("MessagesParsed = %d, want 3 (1 user + 1 text + 1 tool_use)", rr.Stats.MessagesParsed)
	}
	if rr.Stats.LinesSkipped != 4 {
		t.Fatalf("LinesSkipped = %d, want 4", rr.Stats.LinesSkipped)
	}
	for typ, want := range map[string]int{
		"queue-operation": 1,
		"assistant:meta":  1,
		"attachment":      1,
		"<invalid_json>":  1,
	} {
		if got := rr.Stats.SkippedTypes[typ]; got != want {
			t.Errorf("SkippedTypes[%q] = %d, want %d (all=%v)", typ, got, want, rr.Stats.SkippedTypes)
		}
	}
}

// TestRealTranscriptFixtures verifies that our parsers extract every user,
// tool and assistant message from real (sanitized) transcripts produced by the
// current CLI versions, and that TranscriptStats accurately counts skipped
// plumbing lines.
//
// Captured CLI versions:
//   - Claude Code: 2.1.334 (testdata/claude_code_2.1.334.jsonl)
//   - Codex CLI:   0.173.0 (testdata/codex_0.173.0.jsonl)
func TestRealTranscriptFixtures(t *testing.T) {
	t.Run("claude-code 2.1.334", func(t *testing.T) {
		rr, err := ReadTranscript(ClaudeCode, filepath.Join("testdata", "claude_code_2.1.334.jsonl"), 0)
		if err != nil {
			t.Fatal(err)
		}
		if rr.Stats.LinesRead != 29 {
			t.Fatalf("LinesRead = %d, want 29", rr.Stats.LinesRead)
		}
		if rr.Stats.MessagesParsed != 4 || len(rr.Messages) != 4 {
			t.Fatalf("MessagesParsed = %d (len=%d), want 4: %+v", rr.Stats.MessagesParsed, len(rr.Messages), rr.Messages)
		}
		if rr.Stats.LinesSkipped != 25 {
			t.Fatalf("LinesSkipped = %d, want 25 (skipped_types=%v)", rr.Stats.LinesSkipped, rr.Stats.SkippedTypes)
		}
		wantRoles := []string{"user", "tool", "tool", "assistant"}
		wantSubstr := []string{"Run 'ls'", "[tool Bash] ls", "[tool result] hello.txt", "hello.txt"}
		for i := range wantRoles {
			if rr.Messages[i].Role != wantRoles[i] {
				t.Errorf("msg[%d].Role = %q, want %q", i, rr.Messages[i].Role, wantRoles[i])
			}
			if !strings.Contains(rr.Messages[i].Content, wantSubstr[i]) {
				t.Errorf("msg[%d].Content = %q, want substring %q", i, rr.Messages[i].Content, wantSubstr[i])
			}
		}
		if rr.Stats.SkippedTypes["attachment"] == 0 || rr.Stats.SkippedTypes["queue-operation"] == 0 {
			t.Errorf("expected skipped plumbing types in %v", rr.Stats.SkippedTypes)
		}
	})

	t.Run("codex 0.173.0", func(t *testing.T) {
		rr, err := ReadTranscript(Codex, filepath.Join("testdata", "codex_0.173.0.jsonl"), 0)
		if err != nil {
			t.Fatal(err)
		}
		if rr.Stats.LinesRead != 25 {
			t.Fatalf("LinesRead = %d, want 25", rr.Stats.LinesRead)
		}
		if rr.Stats.MessagesParsed != 5 || len(rr.Messages) != 5 {
			t.Fatalf("MessagesParsed = %d (len=%d), want 5: %+v", rr.Stats.MessagesParsed, len(rr.Messages), rr.Messages)
		}
		if rr.Stats.LinesSkipped != 20 {
			t.Fatalf("LinesSkipped = %d, want 20 (skipped_types=%v)", rr.Stats.LinesSkipped, rr.Stats.SkippedTypes)
		}
		wantRoles := []string{"user", "assistant", "tool", "tool", "assistant"}
		wantSubstr := []string{"Run 'ls'", "ls", "[tool exec]", "hello.txt", "hello.txt"}
		for i := range wantRoles {
			if rr.Messages[i].Role != wantRoles[i] {
				t.Errorf("msg[%d].Role = %q, want %q", i, rr.Messages[i].Role, wantRoles[i])
			}
			if !strings.Contains(rr.Messages[i].Content, wantSubstr[i]) {
				t.Errorf("msg[%d].Content = %q, want substring %q", i, rr.Messages[i].Content, wantSubstr[i])
			}
		}
		if rr.Stats.SkippedTypes["response_item:message:developer"] == 0 || rr.Stats.SkippedTypes["session_meta"] == 0 {
			t.Errorf("expected skipped plumbing types in %v", rr.Stats.SkippedTypes)
		}
	})
}
