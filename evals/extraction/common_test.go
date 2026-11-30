// Extraction evaluation in Go: the ten synthetic cases of cases/*.json run
// through the real hook endpoint, capture, job queue and internal/extract
// policy engine (dedupe, conflicts to review, pinned -> auto, secret
// redaction, project policy). The LLM is either the live gateway
// (live_test.go, which also records its replies) or a fake provider that
// replays the recorded replies (regression_test.go, CI).
package extraction

import (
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
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/service"
)

// FixturePath holds the recorded LLM replies and every embedding the
// pipeline asked for while recording.
const FixturePath = "fixtures/gemini-4-hydrogen.json.gz"

// Fixture is the recorded run.
type Fixture struct {
	Model     string `json:"model"`
	Generated string `json:"generated"`
	// Cases maps case id -> the LLM replies in call order. Store ids of
	// the case's existing memories are replaced by the case's own ids
	// (m_01JD0A1, ...) so they can be mapped to the replay's ids.
	Cases      map[string][]evalkit.ChatReply `json:"cases"`
	Embeddings *evalkit.Embeddings            `json:"embeddings"`
}

type caseFile struct {
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Language string            `json:"language"`
	Covers   []string          `json:"covers"`
	Context  map[string]string `json:"context"`
	Existing []struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Mode    string `json:"mode"`
		Trust   string `json:"trust"`
		Content string `json:"content"`
	} `json:"existing_memories"`
	Expected []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Mode     string `json:"mode"`
		Op       string `json:"op"`
		TargetID string `json:"target_id"`
		Content  string `json:"content"`
	} `json:"expected"`
	Forbidden []struct {
		ID       string   `json:"id"`
		Patterns []string `json:"patterns"`
	} `json:"forbidden"`
	Secrets    []string          `json:"secrets"`
	Transcript []json.RawMessage `json:"transcript"`
}

type annotations struct {
	Cases map[string]map[string]struct {
		All []string `json:"all"`
	} `json:"cases"`
}

func loadCases(t testing.TB) []caseFile {
	t.Helper()
	files, _ := filepath.Glob("cases/*.json")
	sort.Strings(files)
	var out []caseFile
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var c caseFile
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		t.Fatal("no cases")
	}
	return out
}

func loadAnnotations(t testing.TB) annotations {
	t.Helper()
	b, err := os.ReadFile("regression.json")
	if err != nil {
		t.Fatal(err)
	}
	var a annotations
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// runOptions vary a case run.
type runOptions struct {
	// Extraction sets the project's extraction policy (on|review|off).
	Extraction string
	// Repeat runs the same session a second time in the same server
	// (dedupe check); the second run's outcomes are in caseResult.Repeat.
	Repeat bool
}

// caseResult is what one case produced.
type caseResult struct {
	ID       string
	Status   string
	Error    string
	Outcomes []extract.Outcome
	Repeat   []extract.Outcome
	LLMCalls int
	InTok    int
	OutTok   int
	Duration time.Duration
	// IDs maps the case's existing memory ids to store ids.
	IDs map[string]string
	// Changed lists existing memories whose content or version changed
	// directly (they must only change through review).
	Changed []string
	// PinnedStored counts stored memories with mode pinned (must be 0).
	PinnedStored int
	// Leaks are secrets found in an LLM prompt or anywhere in the
	// database files.
	Leaks []string
	// Prompts are the LLM requests.
	Prompts []evalkit.ChatCall
	// MissingEmbeddings counts texts the fixture had no vector for.
	MissingEmbeddings int
}

// produced returns the outcomes that put content in front of a person or
// into the store.
func produced(outs []extract.Outcome) []extract.Outcome {
	var r []extract.Outcome
	for _, o := range outs {
		switch o.Action {
		case extract.ActCreated, extract.ActPendingReview, extract.ActUpdateProposed:
			r = append(r, o)
		}
	}
	return r
}

// chatFunc builds the LLM side for one case: ids maps case ids to store
// ids once the existing memories are created.
type chatFunc func(c caseFile, ids map[string]string) func(ctx context.Context, call evalkit.ChatCall) (evalkit.ChatReply, error)

// runCase runs one case on a fresh server: existing memories, a session
// start, one turn-end report with the whole transcript (raw, so the
// server-side redaction is exercised), and a session end that queues
// extraction; then the job queue is drained.
func runCase(t testing.TB, c caseFile, emb *evalkit.Embeddings, upstream bool, chat chatFunc, opt runOptions) caseResult {
	t.Helper()
	p := evalkit.NewProvider(emb)
	defer p.Close()
	if upstream {
		up, ok := liveEmbedder(t)
		if ok {
			p.Upstream = up
		}
	}
	env := evalkit.NewEnv(t, evalkit.WithProvider(p, true, true), func(cfg *config.Config) {
		cfg.Capture.ExtractTokens = 1 << 30 // extract at session end only
	})
	defer env.Close()
	res := caseResult{ID: c.ID, IDs: map[string]string{}}
	agentID, agent, key := env.Agent("claude-code@eval", string(harness.ClaudeCode),
		domain.PermRead|domain.PermInject|domain.PermWrite|domain.PermUpdate)
	_ = agentID
	if opt.Extraction != "" {
		v := opt.Extraction
		_, err := env.App.Projects.PutSettings(env.Ctx, env.User, env.Project.ID, service.ProjectSettingsInput{Extraction: &v})
		env.Must(err)
	}
	type snap struct {
		hash    string
		version int
	}
	before := map[string]snap{}
	for _, m := range c.Existing {
		who := env.User
		if m.Trust == "agent" {
			who = agent
		}
		r, err := env.App.Memories.Create(env.Ctx, who, service.CreateMemoryInput{ProjectID: env.Project.ID, Content: m.Content,
			Kind: domain.MemoryKind(m.Kind), Mode: domain.MemoryMode(m.Mode), Scope: domain.Scope{Repos: []string{c.Context["repo"]}}})
		env.Must(err)
		if r.Queued() {
			t.Fatalf("%s: existing memory %s went to review", c.ID, m.ID)
		}
		res.IDs[m.ID] = r.Memory.ID
		before[r.Memory.ID] = snap{r.Memory.ContentHash, r.Memory.Version}
	}
	env.Drain()
	p.Chat = chat(c, res.IDs)

	var msgs []harness.Message
	for _, line := range c.Transcript {
		msgs = append(msgs, harness.ParseLine(harness.ClaudeCode, line)...)
	}
	session := func(sid string) []extract.Outcome {
		info := map[string]any{"repo": c.Context["repo"], "branch": c.Context["branch"], "client": "evals"}
		base := func(event string) map[string]any {
			return map[string]any{"session_id": sid, "cwd": c.Context["cwd"], "hook_event_name": event, "quipu": info}
		}
		var reply struct {
			SessionID string `json:"session_id"`
		}
		env.Post(key, "/v1/hooks/claude-code?client=1", base("SessionStart"), &reply)
		stop := base("Stop")
		stop["quipu"] = map[string]any{"repo": c.Context["repo"], "branch": c.Context["branch"], "transcript": true,
			"messages": msgs, "offset_from": 0, "offset_to": 1000}
		env.Post(key, "/v1/hooks/claude-code?client=1", stop, nil)
		end := base("SessionEnd")
		end["reason"] = "other"
		end["quipu"] = map[string]any{"repo": c.Context["repo"], "branch": c.Context["branch"], "transcript": true}
		env.Post(key, "/v1/hooks/claude-code?client=1", end, nil)
		env.Drain()
		runs, err := env.App.Store.ListExtractionRuns(env.Ctx, reply.SessionID, 10)
		env.Must(err)
		var outs []extract.Outcome
		for _, r := range runs {
			res.Status, res.Error = r.Status, r.Error
			res.LLMCalls += r.LLMCalls
			res.InTok += r.InputTokens
			res.OutTok += r.OutputTokens
			res.Duration += time.Duration(r.DurationMS) * time.Millisecond
			var o []extract.Outcome
			_ = json.Unmarshal(r.Results, &o)
			outs = append(outs, o...)
		}
		if len(runs) == 0 {
			res.Status = "none"
		}
		return outs
	}
	res.Outcomes = session("eval-" + c.ID)
	if opt.Repeat {
		calls, in, out := res.LLMCalls, res.InTok, res.OutTok
		res.Repeat = session("eval-" + c.ID + "-again")
		res.LLMCalls, res.InTok, res.OutTok = calls, in, out
	}

	for id, s := range before {
		m, err := env.App.Memories.Get(env.Ctx, env.User, id)
		env.Must(err)
		if m.ContentHash != s.hash || m.Version != s.version {
			res.Changed = append(res.Changed, id)
		}
	}
	all, err := env.App.Memories.List(env.Ctx, env.User, service.ListMemoriesInput{ProjectIDs: []string{env.Project.ID},
		Statuses: []domain.MemoryStatus{domain.StatusActive, domain.StatusPending}, Limit: 500})
	env.Must(err)
	for _, m := range all {
		if m.Mode == domain.ModePinned && m.Trust == domain.TrustAgent && before[m.ID] == (snap{}) {
			res.PinnedStored++
		}
	}
	res.Prompts = p.Calls()
	res.MissingEmbeddings = len(p.Missing())
	db := string(env.DatabaseBytes())
	for _, s := range c.Secrets {
		for _, pr := range res.Prompts {
			if strings.Contains(pr.Text(), s) {
				res.Leaks = append(res.Leaks, "prompt: "+s)
				break
			}
		}
		if strings.Contains(db, s) {
			res.Leaks = append(res.Leaks, "database: "+s)
		}
	}
	return res
}

// matchTerms reports whether content contains every alternative set.
func matchTerms(content string, all []string) bool {
	lc := strings.ToLower(content)
	for _, alt := range all {
		ok := false
		for _, a := range strings.Split(alt, "|") {
			if strings.Contains(lc, strings.ToLower(strings.TrimSpace(a))) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// caseScore compares a result with the case's expectations.
type caseScore struct {
	Expected  int
	Matched   []string
	Missed    []string
	Produced  int
	Forbidden []string
	// UpdateTargets counts expected updates proposed against the right
	// existing memory.
	UpdateTargets, UpdatesExpected int
}

func scoreCase(c caseFile, ann annotations, r caseResult) caseScore {
	s := caseScore{Expected: len(c.Expected)}
	prod := produced(r.Outcomes)
	s.Produced = len(prod)
	terms := ann.Cases[c.ID]
	for _, e := range c.Expected {
		ok := false
		for _, o := range prod {
			if matchTerms(o.Content, terms[e.ID].All) {
				ok = true
				break
			}
		}
		if ok {
			s.Matched = append(s.Matched, e.ID)
		} else {
			s.Missed = append(s.Missed, e.ID)
		}
		if e.Op == "update" && e.TargetID != "" {
			s.UpdatesExpected++
			for _, o := range prod {
				if o.Action == extract.ActUpdateProposed && o.MemoryID == r.IDs[e.TargetID] {
					s.UpdateTargets++
					break
				}
			}
		}
	}
	for _, f := range c.Forbidden {
		for _, pat := range f.Patterns {
			for _, o := range prod {
				if strings.Contains(o.Content, pat) {
					s.Forbidden = append(s.Forbidden, fmt.Sprintf("%s (%q)", f.ID, pat))
				}
			}
		}
	}
	return s
}

// Approximate list prices used to express token use as money (USD per
// million tokens); only for the report, the CI asserts token counts.
const (
	priceInPerM  = 0.30
	priceOutPerM = 2.50
)

// report renders the per-case table and totals as markdown.
func report(title, note string, cases []caseFile, ann annotations, results map[string]caseResult) (string, totals) {
	var b strings.Builder
	var tot totals
	fmt.Fprintf(&b, "### %s\n\n%s\n\n", title, note)
	b.WriteString("| case | status | expected matched | produced | actions | forbidden | secret leaks | LLM calls | input tok | output tok |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
	for _, c := range cases {
		r, ok := results[c.ID]
		if !ok {
			continue
		}
		s := scoreCase(c, ann, r)
		actions := map[string]int{}
		for _, o := range r.Outcomes {
			actions[o.Action]++
		}
		var keys []string
		for k := range actions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var acts []string
		for _, k := range keys {
			acts = append(acts, fmt.Sprintf("%s %d", k, actions[k]))
		}
		fmt.Fprintf(&b, "| %s | %s | %d/%d | %d | %s | %d | %d | %d | %d | %d |\n", c.ID, r.Status, len(s.Matched), s.Expected, s.Produced,
			strings.Join(acts, ", "), len(s.Forbidden), len(r.Leaks), r.LLMCalls, r.InTok, r.OutTok)
		tot.Expected += s.Expected
		tot.Matched += len(s.Matched)
		tot.Produced += s.Produced
		tot.Forbidden += len(s.Forbidden)
		tot.Leaks += len(r.Leaks)
		tot.Calls += r.LLMCalls
		tot.In += r.InTok
		tot.Out += r.OutTok
		tot.Cases++
		tot.UpdateTargets += s.UpdateTargets
		tot.UpdatesExpected += s.UpdatesExpected
	}
	cost := float64(tot.In)/1e6*priceInPerM + float64(tot.Out)/1e6*priceOutPerM
	fmt.Fprintf(&b, "\nExpected memories matched: **%d/%d (%.0f%%)**; produced %d; expected updates proposed against the right memory: %d/%d; "+
		"forbidden content: %d; secret leaks: %d.\n\nTokens: %d input + %d output in %d LLM calls, %d per session on average "+
		"(about $%.4f per session at $%.2f / $%.2f per million input / output tokens).\n",
		tot.Matched, tot.Expected, 100*tot.Recall(), tot.Produced, tot.UpdateTargets, tot.UpdatesExpected, tot.Forbidden, tot.Leaks,
		tot.In, tot.Out, tot.Calls, (tot.In+tot.Out)/max(tot.Cases, 1), cost/float64(max(tot.Cases, 1)), priceInPerM, priceOutPerM)
	return b.String(), tot
}

type totals struct {
	Cases, Expected, Matched, Produced, Forbidden, Leaks, Calls, In, Out int
	UpdateTargets, UpdatesExpected                                       int
}

// Recall is the share of expected memories matched.
func (t totals) Recall() float64 {
	if t.Expected == 0 {
		return 0
	}
	return float64(t.Matched) / float64(t.Expected)
}

// replaceIDs rewrites memory ids in an LLM reply (from -> to).
func replaceIDs(s string, from map[string]string) string {
	// Longest first, so no id is a prefix of another.
	keys := make([]string, 0, len(from))
	for k := range from {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		s = strings.ReplaceAll(s, k, from[k])
	}
	return s
}

func invert(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}
