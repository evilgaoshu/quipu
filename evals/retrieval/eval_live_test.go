//go:build live

// Retrieval eval through the real Go stack (service -> outbox -> job worker
// -> provider -> SQLite vector index -> internal/search), on the dataset of
// docs/research/embedding.md. Needs the model gateway in
// ~/.config/quipu/dev.env:
//
//	go test -tags live -run TestRetrievalEval -v ./evals/retrieval/
//
// Results are written to results-go.json.
package retrieval

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

type memoryRow struct {
	ID      string `json:"id"`
	Lang    string `json:"lang"`
	Content string `json:"content"`
}

type queryRow struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Hard     bool     `json:"hard"`
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"`
}

func readJSONL[T any](t *testing.T, path string) []T {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

type metrics struct {
	Recall5 float64 `json:"recall@5"`
	MRR     float64 `json:"mrr"`
	Hit1    float64 `json:"hit@1"`
	N       int     `json:"n"`
}

type configResult struct {
	Mode    string             `json:"mode"`
	Summary map[string]metrics `json:"summary"`
	Misses  []string           `json:"misses"`
	// QueryLatencyMS is the median end-to-end search latency.
	QueryLatencyMS float64 `json:"query_latency_p50_ms"`
}

type evalConfig struct {
	name      string
	provider  string // "" = no embedding (keyword only)
	ftsWeight float64
}

func TestRetrievalEval(t *testing.T) {
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	mems := readJSONL[memoryRow](t, "memories.jsonl")
	queries := readJSONL[queryRow](t, "queries.jsonl")
	configs := []evalConfig{
		{"hybrid-768 (default, fts_weight 0.5)", provider.Gemini, 0.5},
		{"hybrid-768 (fts_weight 1.0)", provider.Gemini, 1.0},
		{"dense-768 (fts_weight ~0)", provider.Gemini, 1e-9},
		{"hybrid-768 via openai format", provider.OpenAI, 0.5},
		{"keyword only (no embedding)", "", 0.5},
	}
	results := map[string]configResult{}
	var order []string
	only := os.Getenv("QUIPU_EVAL_ONLY") // substring filter on config names
	for _, c := range configs {
		if only != "" && !strings.Contains(c.name, only) {
			continue
		}
		res := runConfig(t, env, c, mems, queries)
		results[c.name] = res
		order = append(order, c.name)
	}

	types := []string{"easy", "hard", "en-en", "zh-zh", "zh-en", "en-zh", "mixed", "ident"}
	var sb strings.Builder
	sb.WriteString("| 配置 | mode | recall@5 | MRR | hit@1 | " + strings.Join(types, " | ") + " | p50 ms | 未全召回 |\n")
	sb.WriteString("|---|---|---|---|---|" + strings.Repeat("---|", len(types)) + "---|---|\n")
	for _, n := range order {
		r := results[n]
		s := r.Summary
		var cells []string
		for _, ty := range types {
			cells = append(cells, fmt.Sprintf("%.2f", s[ty].Recall5))
		}
		fmt.Fprintf(&sb, "| %s | %s | %.3f | %.3f | %.3f | %s | %.0f | %s |\n", n, r.Mode, s["all"].Recall5, s["all"].MRR, s["all"].Hit1,
			strings.Join(cells, " | "), r.QueryLatencyMS, strings.Join(r.Misses, ", "))
	}
	t.Log("\n" + sb.String())
	out, _ := json.MarshalIndent(map[string]any{
		"dataset": map[string]int{"memories": len(mems), "queries": len(queries)},
		"model":   env.EmbedModel, "dim": 768, "results": results, "table": sb.String(),
		"date": time.Now().UTC().Format("2006-01-02"),
	}, "", "  ")
	if err := os.WriteFile("results-go.json", append(out, '\n'), 0o644); err != nil {
		t.Error(err)
	}

	r, ok := results[configs[0].name]
	if !ok {
		return
	}
	def := r.Summary["all"]
	if def.Recall5 < 0.88 || def.MRR < 0.85 {
		t.Errorf("default hybrid regressed: recall@5 %.3f MRR %.3f (research baseline 0.931 / 0.920)", def.Recall5, def.MRR)
	}
}

func runConfig(t *testing.T, env provider.TestEnv, c evalConfig, mems []memoryRow, queries []queryRow) configResult {
	t.Helper()
	ctx := context.Background()
	cfg := config.Default(t.TempDir())
	if c.provider != "" {
		cfg.Embedding = config.EmbeddingConfig{Provider: c.provider, BaseURL: env.BaseURL, APIKey: env.APIKey,
			Model: env.EmbedModel, Dim: 768, Timeout: config.Duration(60 * time.Second)}
	}
	cfg.Search.FTSWeight = c.ftsWeight
	cfg.Search.QueryTimeout = config.Duration(30 * time.Second)
	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Search.Start(ctx); err != nil {
		t.Fatal(err)
	}
	boot, err := a.Users.Bootstrap(ctx, "eval")
	if err != nil {
		t.Fatal(err)
	}
	user := service.PrincipalFor(boot.User)
	byStoreID := map[string]string{}
	for _, m := range mems {
		res, err := a.Memories.Create(ctx, user, service.CreateMemoryInput{ProjectID: boot.Project.ID, Content: m.Content, Kind: domain.KindFact})
		if err != nil {
			t.Fatal(err)
		}
		byStoreID[res.Memory.ID] = m.ID
	}
	// Index through the job queue, as the server does.
	start := time.Now()
	for {
		n, err := a.Jobs.RunOnce(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	if c.provider != "" {
		st, err := a.Search.IndexStatus(ctx)
		if err != nil || st.Indexed != len(mems) {
			t.Fatalf("%s: indexed %+v %v", c.name, st, err)
		}
		t.Logf("%s: indexed %d memories in %v", c.name, st.Indexed, time.Since(start).Round(time.Millisecond))
	}

	per := map[string]metrics{}
	var lat []float64
	mode := ""
	for _, q := range queries {
		qs := time.Now()
		res, err := a.Search.Search(ctx, user, search.Request{Query: q.Query, Limit: 50, NoTouch: true})
		if err != nil {
			t.Fatalf("%s %s: %v", c.name, q.ID, err)
		}
		lat = append(lat, float64(time.Since(qs).Microseconds())/1000)
		if mode == "" || res.Mode != mode {
			if mode != "" {
				mode = "mixed"
			} else {
				mode = res.Mode
			}
		}
		var ranked []string
		for _, it := range res.Items {
			ranked = append(ranked, byStoreID[it.Memory.ID])
		}
		per[q.ID] = score(ranked, q.Relevant)
	}
	sort.Float64s(lat)

	groups := map[string][]string{}
	var misses []string
	for _, q := range queries {
		groups["all"] = append(groups["all"], q.ID)
		groups[q.Type] = append(groups[q.Type], q.ID)
		if q.Hard {
			groups["hard"] = append(groups["hard"], q.ID)
		} else {
			groups["easy"] = append(groups["easy"], q.ID)
		}
		if per[q.ID].Recall5 < 1 {
			misses = append(misses, q.ID)
		}
	}
	summary := map[string]metrics{}
	for g, ids := range groups {
		var m metrics
		for _, id := range ids {
			m.Recall5 += per[id].Recall5
			m.MRR += per[id].MRR
			m.Hit1 += per[id].Hit1
		}
		n := float64(len(ids))
		summary[g] = metrics{Recall5: round3(m.Recall5 / n), MRR: round3(m.MRR / n), Hit1: round3(m.Hit1 / n), N: len(ids)}
	}
	return configResult{Mode: mode, Summary: summary, Misses: misses, QueryLatencyMS: lat[len(lat)/2]}
}

func score(ranked, relevant []string) metrics {
	rel := map[string]bool{}
	for _, r := range relevant {
		rel[r] = true
	}
	var m metrics
	found := 0
	for i, id := range ranked {
		if !rel[id] {
			continue
		}
		if i < 5 {
			found++
		}
		if m.MRR == 0 {
			m.MRR = 1 / float64(i+1)
		}
	}
	m.Recall5 = float64(found) / float64(len(relevant))
	if len(ranked) > 0 && rel[ranked[0]] {
		m.Hit1 = 1
	}
	return m
}

func round3(x float64) float64 { return float64(int(x*1000+0.5)) / 1000 }
