package hooks_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Antigravity's SessionStart gets injectSteps; Stop reports without
// queuing extraction (debounced by volume, no session end).
func TestAntigravityHooks(t *testing.T) {
	f := setup(t)
	pinned := f.memory(f.Alice, "Never push to main directly; open a pull request.", domain.ModePinned, domain.Scope{})
	c := f.Bearer(f.key)
	r := c.Do("POST", "/v1/hooks/antigravity", map[string]any{"session_id": "conv-1", "cwd": f.repoDir, "hook_event_name": "SessionStart"}).Want(http.StatusOK)
	var out struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	r.JSON(&out)
	if len(out.InjectSteps) != 1 || !strings.Contains(out.InjectSteps[0].SystemMessage.SystemMessage, pinned.ID) {
		t.Fatalf("session start: %s", r.Body)
	}
	r = c.Do("POST", "/v1/hooks/antigravity?client=1", map[string]any{"session_id": "conv-1", "cwd": f.repoDir, "hook_event_name": "Stop",
		"quipu": map[string]any{"transcript": true, "offset_from": 0, "offset_to": 10,
			"messages": []map[string]any{{"role": "user", "content": "we ship with make ship"}}}}).Want(http.StatusOK)
	if !strings.Contains(string(r.Body), `"appended":1`) || !strings.Contains(string(r.Body), `"extract_queued":false`) {
		t.Fatalf("stop: %s", r.Body)
	}
	// PreInvocation is not handled.
	r = c.Do("POST", "/v1/hooks/antigravity", map[string]any{"session_id": "conv-1", "hook_event_name": "PreInvocation"}).Want(http.StatusOK)
	if strings.TrimSpace(string(r.Body)) != "{}" {
		t.Fatalf("pre-invocation: %s", r.Body)
	}
}
