package hooklatency

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
)

// TestClientExtractHookLatency measures SessionEnd latency when
// [capture] extractor = "auto" (with no server LLM) triggers a real detached
// background subprocess spawn, plus recursion-guard short-circuit latency
// (QUIPU_HOOK_DISABLE=1).
func TestClientExtractHookLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	env := evalkit.NewEnv(t, func(c *config.Config) {
		c.LLM = config.ProviderConfig{}
		c.Capture.Extractor = config.ExtractorAuto
	})
	_, _, key := env.Agent("claude-code@client-bench", string(harness.ClaudeCode), domain.PermRead|domain.PermInject|domain.PermWrite)
	repo := t.TempDir()
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:acme/bench.git\n"), 0o644)

	// Lightweight detached stub simulating `quipu extract-worker` sleeping in background.
	stub := filepath.Join(t.TempDir(), "worker-stub.sh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nsleep 0.05\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	vals := map[string]string{"QUIPU_URL": env.Server.URL, "QUIPU_API_KEY": key}
	getenv := func(k string) string { return vals[k] }
	spawn := func(_ context.Context, _ hook.SpawnWorkerRequest) error {
		cmd := exec.Command(stub)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
		return nil
	}

	const n = 40
	limit := targetP95
	if raceEnabled {
		limit *= 4
	}

	var spawnDS, disableDS []time.Duration
	for i := 0; i < n; i++ {
		sid := fmt.Sprintf("client-bench-%d", i)
		for _, ev := range []struct {
			name string
			body map[string]any
		}{
			{"UserPromptSubmit", map[string]any{"session_id": sid, "cwd": repo, "hook_event_name": "UserPromptSubmit", "prompt": "remember to run make test"}},
			{"Stop", map[string]any{"session_id": sid, "cwd": repo, "hook_event_name": "Stop", "last_assistant_message": "noted"}},
		} {
			b, _ := json.Marshal(ev.body)
			var out bytes.Buffer
			hook.Run(context.Background(), hook.Options{Harness: harness.ClaudeCode, Event: ev.name, Stdin: bytes.NewReader(b), Stdout: &out, Home: home, Getenv: getenv, SpawnWorker: spawn})
		}

		endBody, _ := json.Marshal(map[string]any{"session_id": sid, "cwd": repo, "hook_event_name": "SessionEnd", "reason": "other"})
		var out bytes.Buffer
		start := time.Now()
		hook.Run(context.Background(), hook.Options{Harness: harness.ClaudeCode, Event: "SessionEnd", Stdin: bytes.NewReader(endBody), Stdout: &out, Home: home, Getenv: getenv, SpawnWorker: spawn})
		spawnDS = append(spawnDS, time.Since(start))

		// Recursion-guarded call (QUIPU_HOOK_DISABLE=1).
		start = time.Now()
		hook.Run(context.Background(), hook.Options{
			Harness: harness.ClaudeCode, Event: "SessionStart", Stdin: bytes.NewReader(endBody), Stdout: &out, Home: home,
			Getenv: func(k string) string {
				if k == hook.EnvHookDisable {
					return "1"
				}
				return vals[k]
			},
		})
		disableDS = append(disableDS, time.Since(start))
	}

	var sb strings.Builder
	sb.WriteString("### Client extraction hook latency (auto mode, no server LLM, real detached spawn)\n\n")
	sb.WriteString("| path | p50 ms | p95 ms | max ms |\n|---|---|---|---|\n")
	for _, row := range []struct {
		name string
		ds   []time.Duration
	}{
		{"SessionEnd (auto client mode + detached spawn)", spawnDS},
		{"SessionStart (QUIPU_HOOK_DISABLE=1 guard)", disableDS},
	} {
		p50, p95, mx := percentile(row.ds, 0.5), percentile(row.ds, 0.95), percentile(row.ds, 1)
		fmt.Fprintf(&sb, "| %s | %s | %s | %s |\n", row.name, ms(p50), ms(p95), ms(mx))
		if p95 > limit {
			t.Errorf("%s: p95 %v > %v", row.name, p95, limit)
		}
	}
	evalkit.Summary(t, sb.String())
}
