// Retrieval evaluation on the dataset of docs/research/embedding.md
// (70 memories, 51 queries; synthetic, written by the authors). Shared by
// the CI regression (regression_test.go, fixture vectors, no network) and
// the live eval (eval_live_test.go, -tags live).
package retrieval

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

// FixturePath holds the gemini-embedding-2 (768) vectors of every memory
// and query text.
const FixturePath = "fixtures/embeddings-gemini-embedding-2-768.json.gz"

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

func readJSONL[T any](t testing.TB, path string) []T {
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

func dataset(t testing.TB) ([]memoryRow, []queryRow) {
	return readJSONL[memoryRow](t, "memories.jsonl"), readJSONL[queryRow](t, "queries.jsonl")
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

// runEval loads the memories into a fresh server through the memory
// service and the job queue (as the server does), then runs every query
// through internal/search. mutate configures the embedding provider (none:
// keyword only).
func runEval(t testing.TB, name string, ftsWeight float64, mems []memoryRow, queries []queryRow, mutate ...func(*config.Config)) configResult {
	t.Helper()
	env := evalkit.NewEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Search.FTSWeight = ftsWeight
		c.Search.QueryTimeout = config.Duration(30 * time.Second)
	}}, mutate...)...)
	defer env.Close()
	ctx, a, user := env.Ctx, env.App, env.User
	byStoreID := map[string]string{}
	for _, m := range mems {
		res, err := a.Memories.Create(ctx, user, service.CreateMemoryInput{ProjectID: env.Project.ID, Content: m.Content, Kind: domain.KindFact})
		if err != nil {
			t.Fatal(err)
		}
		byStoreID[res.Memory.ID] = m.ID
	}
	start := time.Now()
	env.Drain()
	if env.Config.Embedding.Provider != "" {
		st, err := a.Search.IndexStatus(ctx)
		if err != nil || st.Indexed != len(mems) {
			t.Fatalf("%s: indexed %+v %v", name, st, err)
		}
		t.Logf("%s: indexed %d memories in %v", name, st.Indexed, time.Since(start).Round(time.Millisecond))
	}

	per := map[string]metrics{}
	var lat []float64
	mode := ""
	for _, q := range queries {
		qs := time.Now()
		res, err := a.Search.Search(ctx, user, search.Request{Query: q.Query, Limit: 50, NoTouch: true})
		if err != nil {
			t.Fatalf("%s %s: %v", name, q.ID, err)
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

func fmtf(x float64, prec int) string { return strconv.FormatFloat(x, 'f', prec, 64) }

var reportTypes = []string{"easy", "hard", "en-en", "zh-zh", "zh-en", "en-zh", "mixed", "ident"}

// table renders results as a markdown table (English headers).
func table(order []string, results map[string]configResult) string {
	var sb strings.Builder
	sb.WriteString("| config | mode | recall@5 | MRR | hit@1 | " + strings.Join(reportTypes, " | ") + " | p50 ms | not fully recalled |\n")
	sb.WriteString("|---|---|---|---|---|" + strings.Repeat("---|", len(reportTypes)) + "---|---|\n")
	for _, n := range order {
		r := results[n]
		s := r.Summary
		var cells []string
		for _, ty := range reportTypes {
			cells = append(cells, fmtf(s[ty].Recall5, 2))
		}
		sb.WriteString("| " + n + " | " + r.Mode + " | " + fmtf(s["all"].Recall5, 3) + " | " + fmtf(s["all"].MRR, 3) + " | " +
			fmtf(s["all"].Hit1, 3) + " | " + strings.Join(cells, " | ") + " | " + fmtf(r.QueryLatencyMS, 1) + " | " +
			strings.Join(r.Misses, ", ") + " |\n")
	}
	return sb.String()
}
