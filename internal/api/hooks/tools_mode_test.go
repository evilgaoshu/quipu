package hooks_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
)

func TestCaptureToolsModes(t *testing.T) {
	isTrue, isFalse := true, false
	longErr := "[tool result] HEAD " + strings.Repeat("x", 900) + " FINAL_PANIC"
	sample := []map[string]any{
		{"role": "user", "content": "run tests"},
		{"role": "tool", "content": "[tool Bash] go test ./...", "tool_kind": "call"},
		{"role": "tool", "content": "[tool result] ok all passed", "tool_kind": "result", "tool_error": isFalse},
		{"role": "tool", "content": longErr, "tool_kind": "result", "tool_error": isTrue},
		{"role": "tool", "content": "[tool result] legacy unknown outcome"},
		{"role": "tool", "content": "[tool Read] internal/app/app.go"},
		{"role": "assistant", "content": "saw panic"},
	}

	t.Run("truncated default keeps all", func(t *testing.T) {
		f := setup(t)
		f.hook("Stop", map[string]any{"quipu": map[string]any{"transcript": true, "messages": sample, "offset_to": 100}}).Want(http.StatusOK)
		sess := onlySession(t, f)
		evs, err := f.App.Store.ListSessionEvents(f.Ctx, sess.ID, 0, 0)
		f.Must(err)
		if len(evs) != 7 {
			t.Fatalf("truncated kept %d events, want 7: %+v", len(evs), evs)
		}
		if !strings.Contains(evs[3].Content, "…[omitted ") || !strings.Contains(evs[3].Content, "FINAL_PANIC") {
			t.Fatalf("expected head+tail truncation on error result: %q", evs[3].Content)
		}
	})

	t.Run("essential drops only successful results", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.Tools = config.CaptureToolsEssential })
		f.hook("Stop", map[string]any{"quipu": map[string]any{"transcript": true, "messages": sample, "offset_to": 100}}).Want(http.StatusOK)
		sess := onlySession(t, f)
		evs, err := f.App.Store.ListSessionEvents(f.Ctx, sess.ID, 0, 0)
		f.Must(err)
		if len(evs) != 6 {
			t.Fatalf("essential kept %d events, want 6: %+v", len(evs), evs)
		}
		for _, ev := range evs {
			if strings.Contains(ev.Content, "ok all passed") {
				t.Fatalf("essential must drop successful tool result: %+v", evs)
			}
		}
		// Failed result truncated with head+tail; unknown outcome kept.
		if !strings.Contains(evs[2].Content, "…[omitted ") || !strings.Contains(evs[2].Content, "FINAL_PANIC") {
			t.Fatalf("failed result not head+tail truncated: %q", evs[2].Content)
		}
		if !strings.Contains(evs[3].Content, "legacy unknown outcome") {
			t.Fatalf("unknown outcome must be kept as truncated: %+v", evs)
		}
	})

	t.Run("none drops all tool messages", func(t *testing.T) {
		f := setup(t, func(c *config.Config) { c.Capture.Tools = config.CaptureToolsNone })
		f.hook("Stop", map[string]any{"quipu": map[string]any{"transcript": true, "messages": sample, "offset_to": 100}}).Want(http.StatusOK)
		sess := onlySession(t, f)
		evs, err := f.App.Store.ListSessionEvents(f.Ctx, sess.ID, 0, 0)
		f.Must(err)
		if len(evs) != 2 || evs[0].Role != "user" || evs[1].Role != "assistant" {
			t.Fatalf("none kept unexpected events: %+v", evs)
		}
	})
}
