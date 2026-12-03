package hooklatency

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/hook"
)

// TestPromptHookHTTPVsCommandLatency measures the real end-to-end latency of
// Claude Code's UserPromptSubmit hook in HTTP mode (direct POST to
// /v1/hooks/claude-code) vs command mode (spawning the compiled `quipu hook`
// subprocess reading the API key from client.toml).
func TestPromptHookHTTPVsCommandLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	r := newRig(t)

	// Write client.toml so the command hook reads server_url and key from disk
	// without QUIPU_API_KEY in the environment (matching the zero-env path).
	cc := &hook.ClientConfig{
		ServerURL: r.env.Server.URL,
		APIKey:    r.getenv("QUIPU_API_KEY"),
		Keys:      map[string]string{"claude-code": r.getenv("QUIPU_API_KEY")},
	}
	if _, err := hook.SaveClientConfig(r.home, cc); err != nil {
		t.Fatalf("save client.toml: %v", err)
	}

	// Build the real quipu binary once so subprocess startup cost is measured accurately.
	bin := filepath.Join(t.TempDir(), "quipu")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/quipu")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build quipu: %v\n%s", err, out)
	}

	// Warm up session.
	r.call(t, "SessionStart", map[string]any{"session_id": "bench-cmp-0", "source": "startup"})

	const n = 40
	limit := targetP95
	if raceEnabled {
		limit *= 4
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}
	apiKey := r.getenv("QUIPU_API_KEY")
	endpoint := r.env.Server.URL + "/v1/hooks/claude-code"

	callHTTP := func(tb testing.TB, prompt string) time.Duration {
		tb.Helper()
		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "bench-cmp-0",
			"cwd":             r.repo,
			"prompt":          prompt,
		})
		start := time.Now()
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			tb.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := httpClient.Do(req)
		if err != nil {
			tb.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			tb.Fatalf("http hook status %d", resp.StatusCode)
		}
		return time.Since(start)
	}

	// Strip QUIPU_* from subprocess env so it exercises client.toml directly.
	var baseEnv []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "QUIPU_") {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	baseEnv = append(baseEnv, "QUIPU_HOME="+r.home)

	callCommand := func(tb testing.TB, prompt string) time.Duration {
		tb.Helper()
		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      "bench-cmp-0",
			"cwd":             r.repo,
			"prompt":          prompt,
		})
		start := time.Now()
		cmd := exec.Command(bin, "hook", "claude-code", "UserPromptSubmit")
		cmd.Env = baseEnv
		cmd.Stdin = bytes.NewReader(payload)
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			tb.Fatalf("quipu hook command: %v", err)
		}
		return time.Since(start)
	}

	// Warm up binary page cache.
	callHTTP(t, "warmup prompt")
	callCommand(t, "warmup prompt")

	type row struct {
		name string
		fn   func(int) time.Duration
	}
	cases := []row{
		{"UserPromptSubmit HTTP (new prompt)", func(i int) time.Duration {
			return callHTTP(t, fmt.Sprintf("how do I run the database migrations for http change %d", i))
		}},
		{"UserPromptSubmit command (new prompt, subprocess + client.toml)", func(i int) time.Duration {
			return callCommand(t, fmt.Sprintf("how do I run the database migrations for cmd change %d", i))
		}},
		{"UserPromptSubmit HTTP (repeated prompt)", func(i int) time.Duration {
			return callHTTP(t, "how do I release the frontend")
		}},
		{"UserPromptSubmit command (repeated prompt, subprocess + client.toml)", func(i int) time.Duration {
			return callCommand(t, "how do I release the frontend")
		}},
	}

	var sb strings.Builder
	sb.WriteString("### UserPromptSubmit latency: HTTP hook vs command hook (subprocess + client.toml)\n\n")
	fmt.Fprintf(&sb, "n = %d per path, 60 memories, local fake embeddings.\n\n", n)
	sb.WriteString("| mode | p50 ms | p95 ms | max ms |\n|---|---|---|---|\n")
	for _, c := range cases {
		var ds []time.Duration
		for i := 0; i < n; i++ {
			ds = append(ds, c.fn(i))
		}
		p50, p95, mx := percentile(ds, 0.5), percentile(ds, 0.95), percentile(ds, 1)
		fmt.Fprintf(&sb, "| %s | %s | %s | %s |\n", c.name, ms(p50), ms(p95), ms(mx))
		if p95 > limit {
			t.Errorf("%s: p95 %v > %v", c.name, p95, limit)
		}
	}
	fmt.Fprintf(&sb, "\nTarget: p95 < %v per path.\n", targetP95)
	evalkit.Summary(t, sb.String())

	if b, err := os.ReadFile(filepath.Join(r.home, hook.LogFile)); err == nil && strings.Contains(string(b), "ERROR") {
		t.Errorf("hook client errors:\n%s", b)
	}
}
