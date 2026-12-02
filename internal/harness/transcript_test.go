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
