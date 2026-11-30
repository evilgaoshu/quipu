// Package hooklatency measures the hook paths the way M4 did
// (docs/design.md §8: p50 / p95 per path over 20-40 calls), in process: the
// real hook client (internal/hook, as run by `quipu hook`) against a real
// server on a temporary database with 60 memories, with a local fake
// embedding provider so no network is involved. Process start of a command
// hook (about 5 ms, measured in M4) is not included.
//
//	go test -run TestHookLatency -v ./evals/hooklatency/
//	go test -run '^$' -bench . ./evals/hooklatency/
package hooklatency

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/service"
)

// targetP95 is the roadmap's hook latency target (M4: p95 < 300 ms).
const targetP95 = 300 * time.Millisecond

type rig struct {
	env      *evalkit.Env
	home     string
	repo     string
	getenv   func(string) string
	n        int
	transcri string
}

func newRig(tb testing.TB) *rig {
	tb.Helper()
	p := evalkit.NewProvider(evalkit.NewEmbeddings("fake-embedding", 768, ""))
	tb.Cleanup(p.Close)
	env := evalkit.NewEnv(tb, evalkit.WithProvider(p, false, true))
	_, _, key := env.Agent("claude-code@bench", string(harness.ClaudeCode), domain.PermRead|domain.PermInject|domain.PermWrite)
	repo := tb.TempDir()
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:acme/bench.git\n"), 0o644)
	topics := []string{"build", "tests", "lint", "migrations", "deploy", "logging", "errors", "config", "release", "frontend", "api", "database"}
	for i := 0; i < 60; i++ {
		mode := domain.ModeAuto
		if i < 3 {
			mode = domain.ModePinned
		}
		t := topics[i%len(topics)]
		_, err := env.App.Memories.Create(env.Ctx, env.User, service.CreateMemoryInput{ProjectID: env.Project.ID, Mode: mode, Kind: domain.KindProcedure,
			Content: fmt.Sprintf("For %s in the bench repository, rule %d: run make %s-%d and check the %s output before pushing.", t, i, t, i, t),
			Scope:   domain.Scope{Repos: []string{"github.com/acme/bench"}}})
		env.Must(err)
	}
	env.Drain()
	vals := map[string]string{"QUIPU_URL": env.Server.URL, "QUIPU_API_KEY": key}
	return &rig{env: env, home: tb.TempDir(), repo: repo, getenv: func(k string) string { return vals[k] },
		transcri: filepath.Join(repo, "transcript.jsonl")}
}

// call runs one hook invocation and returns its latency and output.
func (r *rig) call(tb testing.TB, event string, in map[string]any) (time.Duration, string) {
	tb.Helper()
	in["hook_event_name"] = event
	in["cwd"] = r.repo
	b, _ := json.Marshal(in)
	var out bytes.Buffer
	start := time.Now()
	hook.Run(context.Background(), hook.Options{Harness: harness.ClaudeCode, Event: event, Stdin: bytes.NewReader(b), Stdout: &out,
		Home: r.home, Getenv: r.getenv})
	return time.Since(start), out.String()
}

// appendTranscript adds lines user/assistant messages to the transcript.
func (r *rig) appendTranscript(lines int) {
	f, _ := os.OpenFile(r.transcri, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	defer f.Close()
	for i := 0; i < lines; i++ {
		r.n++
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		line, _ := json.Marshal(map[string]any{"type": role, "message": map[string]any{"role": role,
			"content": fmt.Sprintf("message %d about the bench repository: run make build-%d before pushing", r.n, r.n)}})
		f.Write(append(line, '\n'))
	}
}

// paths are the measured hook paths; each returns one latency.
func (r *rig) paths() []struct {
	name string
	run  func(tb testing.TB, i int) time.Duration
} {
	type path = struct {
		name string
		run  func(tb testing.TB, i int) time.Duration
	}
	sess := func(i int) string { return fmt.Sprintf("bench-%d", i) }
	return []path{
		{"SessionStart (new session, inject pinned + auto)", func(tb testing.TB, i int) time.Duration {
			d, out := r.call(tb, "SessionStart", map[string]any{"session_id": sess(1000 + i), "source": "startup"})
			if i == 0 && !strings.Contains(out, "additionalContext") {
				tb.Fatalf("session start injected nothing: %q", out)
			}
			return d
		}},
		{"UserPromptSubmit, new prompt", func(tb testing.TB, i int) time.Duration {
			d, _ := r.call(tb, "UserPromptSubmit", map[string]any{"session_id": sess(0), "prompt": fmt.Sprintf("how do I run the database migrations for change %d", i)})
			return d
		}},
		{"UserPromptSubmit, repeated prompt", func(tb testing.TB, i int) time.Duration {
			d, _ := r.call(tb, "UserPromptSubmit", map[string]any{"session_id": sess(0), "prompt": "how do I release the frontend"})
			return d
		}},
		{"Stop, 6-line transcript increment", func(tb testing.TB, i int) time.Duration {
			r.appendTranscript(6)
			d, _ := r.call(tb, "Stop", map[string]any{"session_id": sess(0), "transcript_path": r.transcri, "last_assistant_message": "done"})
			return d
		}},
		{"SessionEnd (queue extraction)", func(tb testing.TB, i int) time.Duration {
			r.call(tb, "UserPromptSubmit", map[string]any{"session_id": sess(2000 + i), "prompt": "remember the release steps"})
			d, _ := r.call(tb, "SessionEnd", map[string]any{"session_id": sess(2000 + i), "reason": "other"})
			return d
		}},
	}
}

func percentile(ds []time.Duration, p float64) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	idx := int(float64(len(s)-1)*p + 0.5)
	return s[idx]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f", float64(d.Microseconds())/1000) }

func TestHookLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	r := newRig(t)
	const n = 40
	limit := targetP95
	if raceEnabled {
		limit *= 4 // the race detector slows everything down
	}
	var sb strings.Builder
	sb.WriteString("### Hook latency (in-process client + server, local fake embeddings)\n\n")
	fmt.Fprintf(&sb, "n = %d per path, 60 memories. Process start of a command hook (~5 ms) not included.\n\n", n)
	sb.WriteString("| path | p50 ms | p95 ms | max ms |\n|---|---|---|---|\n")
	r.call(t, "SessionStart", map[string]any{"session_id": "bench-0", "source": "startup"}) // warm up
	for _, p := range r.paths() {
		var ds []time.Duration
		for i := 0; i < n; i++ {
			ds = append(ds, p.run(t, i))
		}
		p50, p95, mx := percentile(ds, 0.5), percentile(ds, 0.95), percentile(ds, 1)
		fmt.Fprintf(&sb, "| %s | %s | %s | %s |\n", p.name, ms(p50), ms(p95), ms(mx))
		if p95 > limit {
			t.Errorf("%s: p95 %v > %v", p.name, p95, limit)
		}
	}
	fmt.Fprintf(&sb, "\nTarget: p95 < %v per path.\n", targetP95)
	evalkit.Summary(t, sb.String())
	if b, err := os.ReadFile(filepath.Join(r.home, hook.LogFile)); err == nil && strings.Contains(string(b), "ERROR") {
		t.Errorf("hook client errors:\n%s", b)
	}
}

func benchPath(b *testing.B, idx int) {
	r := newRig(b)
	r.call(b, "SessionStart", map[string]any{"session_id": "bench-0", "source": "startup"})
	p := r.paths()[idx]
	var ds []time.Duration
	i := 0
	for b.Loop() {
		ds = append(ds, p.run(b, i))
		i++
	}
	b.ReportMetric(float64(percentile(ds, 0.5).Microseconds())/1000, "p50-ms")
	b.ReportMetric(float64(percentile(ds, 0.95).Microseconds())/1000, "p95-ms")
}

func BenchmarkHookSessionStart(b *testing.B)   { benchPath(b, 0) }
func BenchmarkHookPromptNew(b *testing.B)      { benchPath(b, 1) }
func BenchmarkHookPromptRepeated(b *testing.B) { benchPath(b, 2) }
func BenchmarkHookStop(b *testing.B)           { benchPath(b, 3) }
func BenchmarkHookSessionEnd(b *testing.B)     { benchPath(b, 4) }
