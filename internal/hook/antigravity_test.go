package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// Antigravity sends camelCase input without an event name; the client
// normalises it before posting to /v1/hooks/antigravity.
func TestHookClientAntigravity(t *testing.T) {
	var got []map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/hooks/antigravity" {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]json.RawMessage
		json.Unmarshal(b, &m)
		got = append(got, m)
		out := json.RawMessage("null")
		if len(got) == 1 {
			out = harness.InjectOutput(harness.Antigravity, "SessionStart", "ctx")
		}
		json.NewEncoder(w).Encode(map[string]any{"output": out})
	}))
	defer srv.Close()

	home, ws := t.TempDir(), t.TempDir()
	transcript := filepath.Join(ws, "transcript.jsonl")
	os.WriteFile(transcript, []byte(`{"role":"user","content":"we deploy with make ship"}`+"\n"), 0o600)
	getenv := env(map[string]string{"QUIPU_URL": srv.URL, "QUIPU_API_KEY": "qp_test"})
	input := map[string]any{"conversationId": "conv-1", "workspacePaths": []string{ws}, "transcriptPath": transcript,
		"modelName": "gemini-x", "lastUserInput": "hi"}
	run := func(event string, extra map[string]any) string {
		for k, v := range extra {
			input[k] = v
		}
		in, _ := json.Marshal(input)
		var out bytes.Buffer
		Run(context.Background(), Options{Harness: harness.Antigravity, Event: event, Stdin: bytes.NewReader(in), Stdout: &out, Home: home, Getenv: getenv})
		return out.String()
	}
	out := run("SessionStart", nil)
	if !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, `"systemMessage":{"systemMessage":"ctx"}`) {
		t.Fatalf("output %q", out)
	}
	if out := run("Stop", map[string]any{"terminationReason": "model_stop", "fullyIdle": true}); out != "" {
		t.Fatalf("stop printed %q", out)
	}
	if len(got) != 2 {
		t.Fatalf("requests: %d", len(got))
	}
	str := func(m map[string]json.RawMessage, k string) string {
		var s string
		json.Unmarshal(m[k], &s)
		return s
	}
	if str(got[0], "session_id") != "conv-1" || str(got[0], "cwd") != ws || str(got[0], "hook_event_name") != "SessionStart" ||
		str(got[0], "model") != "gemini-x" {
		t.Fatalf("normalised input: %v", got[0])
	}
	var info harness.ClientInfo
	json.Unmarshal(got[1]["quipu"], &info)
	if str(got[1], "hook_event_name") != "Stop" || !info.Transcript || len(info.Messages) != 1 || info.Messages[0].Role != "user" {
		t.Fatalf("stop: %v %+v", got[1], info)
	}
}
