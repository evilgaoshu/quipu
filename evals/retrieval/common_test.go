// Retrieval evaluation harness shared by:
//   - regression_test.go (CI offline regressions with fixture vectors, no network)
//   - integrity_test.go  (dataset schema, balance, and zero-PII/secret checks)
//   - eval_live_test.go  (-tags live, against model gateway in ~/.config/quipu/dev.env)
//   - eval_qdrant_test.go (-tags qdrant, comparing SQLite and Qdrant backends)
//
// Datasets:
//   - memories.jsonl / queries.jsonl: original 70-memory / 51-query baseline
//   - memories_hard.jsonl / queries_hard.jsonl: harder 400-memory / 150-query suite
//     covering near_miss, keyword_adv, mixed_zh_en, outdated_conflict, semantic_paraphrase
package retrieval

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

const (
	// FixturePath holds the gemini-embedding-2 (768) vectors of the 70/51 dataset.
	FixturePath = "fixtures/embeddings-gemini-embedding-2-768.json.gz"
	// HardFixturePath holds the gemini-embedding-2 (768) vectors of the 400/150 dataset.
	HardFixturePath = "fixtures/embeddings-hard-gemini-embedding-2-768.json.gz"
)

// HardCategories lists the 5 required evaluation categories in display order.
var HardCategories = []string{
	"near_miss",
	"keyword_adv",
	"mixed_zh_en",
	"outdated_conflict",
	"semantic_paraphrase",
}

type memoryRow struct {
	ID          string `json:"id"`
	Lang        string `json:"lang"`
	Category    string `json:"category,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Status      string `json:"status,omitempty"`
	Supersedes  string `json:"supersedes,omitempty"`
	Contradicts string `json:"contradicts,omitempty"`
	Content     string `json:"content"`
}

type queryRow struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Category string   `json:"category,omitempty"`
	Hard     bool     `json:"hard"`
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"`
	Avoid    []string `json:"avoid,omitempty"`
	Statuses []string `json:"statuses,omitempty"`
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
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func dataset(t testing.TB) ([]memoryRow, []queryRow) {
	return readJSONL[memoryRow](t, "memories.jsonl"), readJSONL[queryRow](t, "queries.jsonl")
}

func hardDataset(t testing.TB) ([]memoryRow, []queryRow) {
	return readJSONL[memoryRow](t, "memories_hard.jsonl"), readJSONL[queryRow](t, "queries_hard.jsonl")
}

type metrics struct {
	Recall5   float64 `json:"recall@5"`
	MRR       float64 `json:"mrr"`
	Hit1      float64 `json:"hit@1"`
	AvoidHit1 float64 `json:"avoid_hit@1,omitempty"`
	N         int     `json:"n"`
}

// ftsLegStats summarizes per-query FTS hit counts across an evaluation run.
type ftsLegStats struct {
	Queries      int     `json:"queries"`
	ZeroHits     int     `json:"zero_hits"`
	ZeroHitRate  float64 `json:"zero_hit_rate"`
	Min          int     `json:"min"`
	Median       float64 `json:"median"`
	Mean         float64 `json:"mean"`
	Max          int     `json:"max"`
	RelInHits    int     `json:"rel_in_hits"`
	RelInHitRate float64 `json:"rel_in_hit_rate"`
}

// ftsDiagnostics holds per-query FTS hit statistics for:
//   - ActiveLeg: items returned by internal/search with Signals.FTSRank > 0
//   - StoreAND: raw FTS5 AND query (v1.0 semantics)
//   - StoreOR: raw FTS5 OR+BM25 query (all segmented terms OR-ed)
type ftsDiagnostics struct {
	ActiveLeg ftsLegStats `json:"active_leg"`
	StoreAND  ftsLegStats `json:"store_and"`
	StoreOR   ftsLegStats `json:"store_or"`
}

type configResult struct {
	Mode           string             `json:"mode"`
	Summary        map[string]metrics `json:"summary"`
	Misses         []string           `json:"misses"`
	ArchivedLeaks  []string           `json:"archived_leaks,omitempty"`
	FTS            ftsDiagnostics     `json:"fts"`
	QueryLatencyMS float64            `json:"query_latency_p50_ms"`
}

// evalStrategy selects how a retrieval run scores queries against a loaded server.
type evalStrategy string

const (
	// strategyEngine runs internal/search.Engine directly (current hybrid or keyword mode).
	strategyEngine evalStrategy = "engine"
	// strategyPureVector runs the vector leg only (items with VectorRank > 0, no FTS boost).
	strategyPureVector evalStrategy = "pure_vector"
	// strategyOldHybridAND reproduces v1.0 hybrid fusion: vector leg + raw FTS5 AND leg via RRF.
	strategyOldHybridAND evalStrategy = "old_hybrid_and"
)

type loadedCorpus struct {
	byStoreID    map[string]string
	storeIDByRow map[string]string
	archivedIDs  map[string]bool
	superseded   map[string]bool
	activeCount  int
}

func loadCorpus(t testing.TB, env *evalkit.Env, name string, mems []memoryRow) loadedCorpus {
	t.Helper()
	ctx, a, user := env.Ctx, env.App, env.User
	lc := loadedCorpus{
		byStoreID:    make(map[string]string, len(mems)),
		storeIDByRow: make(map[string]string, len(mems)),
		archivedIDs:  map[string]bool{},
		superseded:   map[string]bool{},
	}
	for _, m := range mems {
		kind := domain.KindFact
		if m.Kind != "" {
			kind = domain.MemoryKind(m.Kind)
		}
		res, err := a.Memories.Create(ctx, user, service.CreateMemoryInput{
			ProjectID: env.Project.ID,
			Content:   m.Content,
			Kind:      kind,
		})
		if err != nil {
			t.Fatalf("%s create %s: %v", name, m.ID, err)
		}
		if len(res.Memory.Redactions) > 0 {
			t.Fatalf("%s memory %s triggered secret redaction %v", name, m.ID, res.Memory.Redactions)
		}
		lc.byStoreID[res.Memory.ID] = m.ID
		lc.storeIDByRow[m.ID] = res.Memory.ID
		if m.Status == string(domain.StatusArchived) {
			lc.archivedIDs[m.ID] = true
		} else {
			lc.activeCount++
		}
	}
	// Wire supersedes / contradicts relations after all memories exist.
	for _, m := range mems {
		fromID := lc.storeIDByRow[m.ID]
		if m.Supersedes != "" {
			toID, ok := lc.storeIDByRow[m.Supersedes]
			if !ok {
				t.Fatalf("%s memory %s supersedes unknown %s", name, m.ID, m.Supersedes)
			}
			if _, err := a.Memories.AddRelation(ctx, user, fromID, service.AddRelationInput{
				ToID: toID,
				Type: domain.RelSupersedes,
			}); err != nil {
				t.Fatalf("%s supersedes %s -> %s: %v", name, m.ID, m.Supersedes, err)
			}
			lc.superseded[m.Supersedes] = true
		}
		if m.Contradicts != "" {
			toID, ok := lc.storeIDByRow[m.Contradicts]
			if !ok {
				t.Fatalf("%s memory %s contradicts unknown %s", name, m.ID, m.Contradicts)
			}
			if _, err := a.Memories.AddRelation(ctx, user, fromID, service.AddRelationInput{
				ToID: toID,
				Type: domain.RelContradicts,
			}); err != nil {
				t.Fatalf("%s contradicts %s -> %s: %v", name, m.ID, m.Contradicts, err)
			}
		}
	}
	// Archive obsolete memories before draining so index jobs remove/skip their vectors.
	for _, m := range mems {
		if m.Status == string(domain.StatusArchived) {
			if _, err := a.Memories.Archive(ctx, user, lc.storeIDByRow[m.ID], "archived in eval dataset"); err != nil {
				t.Fatalf("%s archive %s: %v", name, m.ID, err)
			}
		}
	}
	start := time.Now()
	env.Drain()
	if env.Config.Embedding.Provider != "" {
		st, err := a.Search.IndexStatus(ctx)
		if err != nil || st.Indexed != lc.activeCount {
			t.Fatalf("%s: indexed %+v (want %d active) %v", name, st, lc.activeCount, err)
		}
		t.Logf("%s: indexed %d active memories (%d total) in %v", name, st.Indexed, len(mems), time.Since(start).Round(time.Millisecond))
	}
	return lc
}

// runEval loads the memories into a fresh server through the memory
// service and the job queue (as the server does), then runs every query
// through internal/search. mutate configures the embedding provider and/or
// index backend (none: keyword only on SQLite).
func runEval(t testing.TB, name string, ftsWeight float64, mems []memoryRow, queries []queryRow, mutate ...func(*config.Config)) configResult {
	t.Helper()
	return runEvalWithStrategy(t, name, strategyEngine, ftsWeight, mems, queries, mutate...)
}

func runEvalWithStrategy(t testing.TB, name string, strat evalStrategy, ftsWeight float64, mems []memoryRow, queries []queryRow, mutate ...func(*config.Config)) configResult {
	t.Helper()
	engineFTSWeight := ftsWeight
	if strat == strategyPureVector || strat == strategyOldHybridAND {
		// Suppress FTS influence so Search returns the exact vector ranking from a.Index.
		engineFTSWeight = 1e-9
	}
	env := evalkit.NewEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Search.FTSWeight = engineFTSWeight
		c.Search.QueryTimeout = config.Duration(30 * time.Second)
	}}, mutate...)...)
	defer func() {
		cleanupQdrantSpace(env)
		env.Close()
	}()
	lc := loadCorpus(t, env, name, mems)
	return evalLoaded(t, env, lc, name, strat, ftsWeight, queries, true)
}

// runVectorAndOldHybrid loads the corpus once with suppressed FTS and evaluates
// both Pure Vector and Old Hybrid (AND) from the exact same vector ranking so
// offline/Qdrant suites avoid duplicate corpus loading and embedding work.
func runVectorAndOldHybrid(t testing.TB, label string, ftsWeight float64, mems []memoryRow, queries []queryRow, mutate ...func(*config.Config)) (pureVec, oldHybrid configResult) {
	t.Helper()
	env := evalkit.NewEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Search.FTSWeight = 1e-9
		c.Search.QueryTimeout = config.Duration(30 * time.Second)
	}}, mutate...)...)
	defer func() {
		cleanupQdrantSpace(env)
		env.Close()
	}()
	lc := loadCorpus(t, env, label, mems)

	ctx, a, user := env.Ctx, env.App, env.User
	candidates := env.Config.Search.Candidates
	if candidates <= 0 {
		candidates = 50
	}
	rrfK := env.Config.Search.RRFK
	if rrfK <= 0 {
		rrfK = 60
	}
	vecWeight := env.Config.Search.VectorWeight
	if vecWeight <= 0 {
		vecWeight = 1
	}

	perVec := map[string]metrics{}
	perOld := map[string]metrics{}
	var latVec, latOld []float64
	var leaksVec, leaksOld []string
	var andCounts, zeroCounts []int
	andRelHits := 0

	for _, q := range queries {
		statuses := queryStatuses(q)
		req := search.Request{Query: q.Query, Statuses: statuses, Limit: 50, NoTouch: true}

		qs := time.Now()
		res, err := a.Search.Search(ctx, user, req)
		if err != nil {
			t.Fatalf("%s %s: %v", label, q.ID, err)
		}
		vecMS := float64(time.Since(qs).Microseconds()) / 1000

		as := time.Now()
		andHits, err := rawFTSSearch(ctx, a.Store, env.Project.ID, q.Query, statuses, candidates, "AND")
		if err != nil {
			t.Fatalf("%s %s raw AND: %v", label, q.ID, err)
		}
		oldMS := vecMS + float64(time.Since(as).Microseconds())/1000

		andEvalIDs := mapIDs(andHits, lc.byStoreID)
		andCounts = append(andCounts, len(andEvalIDs))
		zeroCounts = append(zeroCounts, 0)
		if anyOverlap(andEvalIDs, q.Relevant) {
			andRelHits++
		}

		rankedVec := rankVectorOnly(res.Items, lc.byStoreID, rrfK, vecWeight)
		rankedOld := fuseOldHybridAND(res.Items, andHits, lc.byStoreID, lc.superseded, rrfK, vecWeight, ftsWeight)

		if len(q.Statuses) == 0 {
			for _, id := range rankedVec {
				if lc.archivedIDs[id] {
					leaksVec = append(leaksVec, fmt.Sprintf("%s:%s", q.ID, id))
				}
			}
			for _, id := range rankedOld {
				if lc.archivedIDs[id] {
					leaksOld = append(leaksOld, fmt.Sprintf("%s:%s", q.ID, id))
				}
			}
		}

		latVec = append(latVec, vecMS)
		latOld = append(latOld, oldMS)
		perVec[q.ID] = score(rankedVec, q.Relevant, q.Avoid)
		perOld[q.ID] = score(rankedOld, q.Relevant, q.Avoid)
	}

	andStats := summarizeFTSCounts(andCounts, andRelHits)
	zeroStats := summarizeFTSCounts(zeroCounts, 0)

	pureVec = buildConfigResult("dense", queries, perVec, latVec, leaksVec, ftsDiagnostics{ActiveLeg: zeroStats, StoreAND: andStats})
	oldHybrid = buildConfigResult("hybrid-and", queries, perOld, latOld, leaksOld, ftsDiagnostics{ActiveLeg: andStats, StoreAND: andStats})
	return pureVec, oldHybrid
}

// evalLoaded runs queries against an already-populated Env.
func evalLoaded(t testing.TB, env *evalkit.Env, lc loadedCorpus, name string, strat evalStrategy, ftsWeight float64, queries []queryRow, includeRawFTS bool) configResult {
	t.Helper()
	ctx, a, user := env.Ctx, env.App, env.User
	candidates := env.Config.Search.Candidates
	if candidates <= 0 {
		candidates = 50
	}
	rrfK := env.Config.Search.RRFK
	if rrfK <= 0 {
		rrfK = 60
	}
	vecWeight := env.Config.Search.VectorWeight
	if vecWeight <= 0 {
		vecWeight = 1
	}

	per := map[string]metrics{}
	var lat []float64
	var archivedLeaks []string
	mode := ""

	activeCounts := make([]int, 0, len(queries))
	activeRelHits := 0
	var andCounts, orCounts []int
	andRelHits, orRelHits := 0, 0

	for _, q := range queries {
		statuses := queryStatuses(q)
		req := search.Request{Query: q.Query, Statuses: statuses, Limit: 50, NoTouch: true}

		qs := time.Now()
		res, err := a.Search.Search(ctx, user, req)
		if err != nil {
			t.Fatalf("%s %s: %v", name, q.ID, err)
		}
		elapsedMS := float64(time.Since(qs).Microseconds()) / 1000

		var andHits, andEvalIDs []string
		if includeRawFTS || strat == strategyOldHybridAND {
			andHits, err = rawFTSSearch(ctx, a.Store, env.Project.ID, q.Query, statuses, candidates, "AND")
			if err != nil {
				t.Fatalf("%s %s raw AND: %v", name, q.ID, err)
			}
			andEvalIDs = mapIDs(andHits, lc.byStoreID)
			andCounts = append(andCounts, len(andEvalIDs))
			if anyOverlap(andEvalIDs, q.Relevant) {
				andRelHits++
			}
		}
		if includeRawFTS {
			orHits, err := rawFTSSearch(ctx, a.Store, env.Project.ID, q.Query, statuses, candidates, "OR")
			if err != nil {
				t.Fatalf("%s %s raw OR: %v", name, q.ID, err)
			}
			orEvalIDs := mapIDs(orHits, lc.byStoreID)
			orCounts = append(orCounts, len(orEvalIDs))
			if anyOverlap(orEvalIDs, q.Relevant) {
				orRelHits++
			}
		}

		var ranked []string
		var runMode string
		var activeFTSIDs []string

		switch strat {
		case strategyEngine:
			runMode = res.Mode
			for _, it := range res.Items {
				eid := lc.byStoreID[it.Memory.ID]
				ranked = append(ranked, eid)
				if it.Signals.FTSRank > 0 {
					activeFTSIDs = append(activeFTSIDs, eid)
				}
			}
		case strategyPureVector:
			runMode = "dense"
			ranked = rankVectorOnly(res.Items, lc.byStoreID, rrfK, vecWeight)
		case strategyOldHybridAND:
			runMode = "hybrid-and"
			ranked = fuseOldHybridAND(res.Items, andHits, lc.byStoreID, lc.superseded, rrfK, vecWeight, ftsWeight)
			activeFTSIDs = andEvalIDs
		default:
			t.Fatalf("unknown eval strategy %q", strat)
		}

		activeCounts = append(activeCounts, len(activeFTSIDs))
		if anyOverlap(activeFTSIDs, q.Relevant) {
			activeRelHits++
		}

		lat = append(lat, elapsedMS)
		if mode == "" || runMode != mode {
			if mode != "" {
				mode = "mixed"
			} else {
				mode = runMode
			}
		}

		if len(q.Statuses) == 0 {
			for _, id := range ranked {
				if lc.archivedIDs[id] {
					archivedLeaks = append(archivedLeaks, fmt.Sprintf("%s:%s", q.ID, id))
				}
			}
		}

		per[q.ID] = score(ranked, q.Relevant, q.Avoid)
	}

	diag := ftsDiagnostics{ActiveLeg: summarizeFTSCounts(activeCounts, activeRelHits)}
	if len(andCounts) > 0 {
		diag.StoreAND = summarizeFTSCounts(andCounts, andRelHits)
	}
	if len(orCounts) > 0 {
		diag.StoreOR = summarizeFTSCounts(orCounts, orRelHits)
	}
	return buildConfigResult(mode, queries, per, lat, archivedLeaks, diag)
}

func buildConfigResult(mode string, queries []queryRow, per map[string]metrics, lat []float64, archivedLeaks []string, diag ftsDiagnostics) configResult {
	latCopy := append([]float64(nil), lat...)
	sort.Float64s(latCopy)

	groups := map[string][]string{}
	var misses []string
	for _, q := range queries {
		groups["all"] = append(groups["all"], q.ID)
		if q.Type != "" {
			groups[q.Type] = append(groups[q.Type], q.ID)
		}
		if q.Category != "" {
			groups[q.Category] = append(groups[q.Category], q.ID)
		}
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
		avoidDenom := 0
		sumAvoid := 0.0
		for _, id := range ids {
			m.Recall5 += per[id].Recall5
			m.MRR += per[id].MRR
			m.Hit1 += per[id].Hit1
			if per[id].AvoidHit1 >= 0 {
				avoidDenom++
				if per[id].AvoidHit1 > 0 {
					sumAvoid += per[id].AvoidHit1
				}
			}
		}
		n := float64(len(ids))
		ah1 := 0.0
		if avoidDenom > 0 {
			ah1 = round3(sumAvoid / float64(avoidDenom))
		}
		summary[g] = metrics{
			Recall5:   round3(m.Recall5 / n),
			MRR:       round3(m.MRR / n),
			Hit1:      round3(m.Hit1 / n),
			AvoidHit1: ah1,
			N:         len(ids),
		}
	}
	p50 := 0.0
	if len(latCopy) > 0 {
		p50 = latCopy[len(latCopy)/2]
	}
	return configResult{
		Mode:           mode,
		Summary:        summary,
		Misses:         misses,
		ArchivedLeaks:  archivedLeaks,
		FTS:            diag,
		QueryLatencyMS: p50,
	}
}

func queryStatuses(q queryRow) []domain.MemoryStatus {
	if len(q.Statuses) == 0 {
		return nil
	}
	out := make([]domain.MemoryStatus, len(q.Statuses))
	for i, s := range q.Statuses {
		out[i] = domain.MemoryStatus(s)
	}
	return out
}

// rawFTSSearch runs a direct SQLite FTS5 query with either "AND" or "OR" over
// textseg.Terms(query), ordered by bm25(memories_fts).
func rawFTSSearch(ctx context.Context, st *store.Store, projectID, query string, statuses []domain.MemoryStatus, limit int, op string) ([]string, error) {
	terms := textseg.Terms(query)
	if len(terms) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(terms))
	for i, term := range terms {
		quoted[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
	}
	match := strings.Join(quoted, " "+op+" ")
	if len(statuses) == 0 {
		statuses = []domain.MemoryStatus{domain.StatusActive}
	}
	args := []any{match, projectID}
	ph := make([]string, len(statuses))
	for i, s := range statuses {
		ph[i] = "?"
		args = append(args, string(s))
	}
	args = append(args, limit)
	sqlQ := `SELECT m.id FROM memories_fts JOIN memories m ON m.seq = memories_fts.rowid
		WHERE memories_fts MATCH ? AND m.project_id = ?
		  AND m.status IN (` + strings.Join(ph, ",") + `)
		ORDER BY bm25(memories_fts), m.updated_at DESC
		LIMIT ?`
	rows, err := st.Query(ctx, sqlQ, args...)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func rankVectorOnly(items []search.Item, byStoreID map[string]string, rrfK int, vecWeight float64) []string {
	type hit struct {
		id         string
		score      float64
		vectorRank int
	}
	var out []hit
	k := float64(rrfK)
	for _, it := range items {
		if it.Signals.VectorRank <= 0 {
			continue
		}
		sc := vecWeight / (k + float64(it.Signals.VectorRank))
		if len(it.Memory.SupersededBy) > 0 {
			sc *= search.SupersededPenalty
		}
		out = append(out, hit{id: byStoreID[it.Memory.ID], score: sc, vectorRank: it.Signals.VectorRank})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].vectorRank < out[j].vectorRank
	})
	ranked := make([]string, len(out))
	for i, h := range out {
		ranked[i] = h.id
	}
	return ranked
}

// fuseOldHybridAND reproduces v1.0 weighted RRF fusion of the vector leg and
// the raw FTS5 AND leg, including SupersededPenalty.
func fuseOldHybridAND(items []search.Item, andStoreIDs []string, byStoreID map[string]string, superseded map[string]bool, rrfK int, vecWeight, ftsWeight float64) []string {
	type fused struct {
		id         string
		score      float64
		vectorRank int
		ftsRank    int
	}
	k := float64(rrfK)
	byID := map[string]*fused{}
	var order []string
	get := func(id string) *fused {
		f := byID[id]
		if f == nil {
			f = &fused{id: id}
			byID[id] = f
			order = append(order, id)
		}
		return f
	}
	for _, it := range items {
		if it.Signals.VectorRank <= 0 {
			continue
		}
		eid := byStoreID[it.Memory.ID]
		f := get(eid)
		f.vectorRank = it.Signals.VectorRank
		f.score += vecWeight / (k + float64(it.Signals.VectorRank))
	}
	for i, sid := range andStoreIDs {
		eid, ok := byStoreID[sid]
		if !ok {
			continue
		}
		f := get(eid)
		f.ftsRank = i + 1
		f.score += ftsWeight / (k + float64(i+1))
	}
	out := make([]fused, 0, len(order))
	for _, id := range order {
		f := *byID[id]
		if superseded[id] {
			f.score *= search.SupersededPenalty
		}
		out = append(out, f)
	}
	rankOr := func(r int) int {
		if r == 0 {
			return 1 << 30
		}
		return r
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].score != out[b].score {
			return out[a].score > out[b].score
		}
		if ra, rb := rankOr(out[a].vectorRank), rankOr(out[b].vectorRank); ra != rb {
			return ra < rb
		}
		return rankOr(out[a].ftsRank) < rankOr(out[b].ftsRank)
	})
	ranked := make([]string, len(out))
	for i, f := range out {
		ranked[i] = f.id
	}
	return ranked
}

// cleanupQdrantSpace removes any temporary Qdrant collection created during a
// test run when backend == "qdrant".
func cleanupQdrantSpace(env *evalkit.Env) {
	if env.Config.Index.Backend != "qdrant" {
		return
	}
	ctx := env.Ctx
	if spaces, err := env.App.Index.Spaces(ctx); err == nil {
		for _, s := range spaces {
			_ = env.App.Index.Retire(ctx, s.ID)
		}
	}
	_, _ = env.App.Store.Exec(ctx, `UPDATE embedding_spaces SET status = 'retired'`)
	_, _, _ = env.App.Index.Prune(ctx)
}

func mapIDs(storeIDs []string, byStoreID map[string]string) []string {
	out := make([]string, 0, len(storeIDs))
	for _, sid := range storeIDs {
		if eid, ok := byStoreID[sid]; ok {
			out = append(out, eid)
		}
	}
	return out
}

func anyOverlap(got, want []string) bool {
	if len(got) == 0 || len(want) == 0 {
		return false
	}
	w := make(map[string]bool, len(want))
	for _, id := range want {
		w[id] = true
	}
	for _, id := range got {
		if w[id] {
			return true
		}
	}
	return false
}

func summarizeFTSCounts(counts []int, relInHits int) ftsLegStats {
	n := len(counts)
	if n == 0 {
		return ftsLegStats{}
	}
	cp := append([]int(nil), counts...)
	sort.Ints(cp)
	zeros, sum := 0, 0
	for _, c := range cp {
		if c == 0 {
			zeros++
		}
		sum += c
	}
	var med float64
	if n%2 == 1 {
		med = float64(cp[n/2])
	} else {
		med = float64(cp[n/2-1]+cp[n/2]) / 2
	}
	return ftsLegStats{
		Queries:      n,
		ZeroHits:     zeros,
		ZeroHitRate:  round3(float64(zeros) / float64(n)),
		Min:          cp[0],
		Median:       round3(med),
		Mean:         round3(float64(sum) / float64(n)),
		Max:          cp[n-1],
		RelInHits:    relInHits,
		RelInHitRate: round3(float64(relInHits) / float64(n)),
	}
}

func score(ranked, relevant, avoid []string) metrics {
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
	if len(avoid) == 0 {
		m.AvoidHit1 = -1
	} else {
		av := map[string]bool{}
		for _, a := range avoid {
			av[a] = true
		}
		if len(ranked) > 0 && av[ranked[0]] {
			m.AvoidHit1 = 1
		}
	}
	return m
}

func round3(x float64) float64 { return float64(int(x*1000+0.5)) / 1000 }

func fmtf(x float64, prec int) string { return strconv.FormatFloat(x, 'f', prec, 64) }

var reportTypes = []string{"easy", "hard", "en-en", "zh-zh", "zh-en", "en-zh", "mixed", "ident"}

// table renders results on the 70/51 dataset as a markdown table (English headers).
func table(order []string, results map[string]configResult) string {
	return tableWithColumns(order, results, reportTypes, false)
}

// hardTable renders results on the 400/150 dataset grouped by the 5 hard categories.
func hardTable(order []string, results map[string]configResult) string {
	return tableWithColumns(order, results, HardCategories, true)
}

func tableWithColumns(order []string, results map[string]configResult, cols []string, showAvoid bool) string {
	var sb strings.Builder
	sb.WriteString("| config | mode | recall@5 | MRR | hit@1 |")
	if showAvoid {
		sb.WriteString(" avoid@1 |")
	}
	sb.WriteString(" " + strings.Join(cols, " | ") + " | p50 ms | misses |\n")
	sb.WriteString("|---|---|---|---|---|")
	if showAvoid {
		sb.WriteString("---|")
	}
	sb.WriteString(strings.Repeat("---|", len(cols)) + "---|---|\n")
	for _, n := range order {
		r := results[n]
		s := r.Summary
		var cells []string
		for _, ty := range cols {
			cells = append(cells, fmtf(s[ty].Recall5, 2))
		}
		missStr := strings.Join(r.Misses, ", ")
		if len(r.Misses) > 12 {
			missStr = fmt.Sprintf("%d queries (%s, ...)", len(r.Misses), strings.Join(r.Misses[:8], ", "))
		}
		sb.WriteString("| " + n + " | " + r.Mode + " | " + fmtf(s["all"].Recall5, 3) + " | " + fmtf(s["all"].MRR, 3) + " | " +
			fmtf(s["all"].Hit1, 3) + " |")
		if showAvoid {
			sb.WriteString(" " + fmtf(s["all"].AvoidHit1, 3) + " |")
		}
		sb.WriteString(" " + strings.Join(cells, " | ") + " | " + fmtf(r.QueryLatencyMS, 1) + " | " + missStr + " |\n")
	}
	return sb.String()
}

// runEvalFast runs internal/search.Engine directly without computing the extra
// raw FTS5 AND/OR diagnostic passes (for secondary runs after diagnostics have
// already been collected once for the corpus).
func runEvalFast(t testing.TB, name string, ftsWeight float64, mems []memoryRow, queries []queryRow, mutate ...func(*config.Config)) configResult {
	t.Helper()
	env := evalkit.NewEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Search.FTSWeight = ftsWeight
		c.Search.QueryTimeout = config.Duration(30 * time.Second)
	}}, mutate...)...)
	defer func() {
		cleanupQdrantSpace(env)
		env.Close()
	}()
	lc := loadCorpus(t, env, name, mems)
	return evalLoaded(t, env, lc, name, strategyEngine, ftsWeight, queries, false)
}

// ftsDiagTable renders per-query FTS hit-count diagnostics for one or more configs.
func ftsDiagTable(order []string, results map[string]configResult) string {
	var sb strings.Builder
	sb.WriteString("| config | leg | zero-hit | zero-rate | min | median | mean | max | rel-in-hits |\n")
	sb.WriteString("|---|---|---|---|---|---|---|---|---|\n")
	writeRow := func(cfg, leg string, st ftsLegStats) {
		sb.WriteString(fmt.Sprintf("| %s | %s | %d/%d | %.1f%% | %d | %.1f | %.2f | %d | %d/%d (%.1f%%) |\n",
			cfg, leg, st.ZeroHits, st.Queries, st.ZeroHitRate*100, st.Min, st.Median, st.Mean, st.Max,
			st.RelInHits, st.Queries, st.RelInHitRate*100))
	}
	wroteRaw := false
	for _, n := range order {
		r := results[n]
		writeRow(n, "active", r.FTS.ActiveLeg)
		if !wroteRaw && r.FTS.StoreAND.Queries > 0 && r.FTS.StoreOR.Queries > 0 {
			writeRow("(raw FTS5)", "AND", r.FTS.StoreAND)
			writeRow("(raw FTS5)", "OR+BM25", r.FTS.StoreOR)
			wroteRaw = true
		}
	}
	return sb.String()
}

// hardCategoryTable renders per-category recall@5 / MRR / hit@1 / avoid@1 across configs.
func hardCategoryTable(order []string, results map[string]configResult) string {
	var sb strings.Builder
	sb.WriteString("| category | " + strings.Join(order, " | ") + " |\n")
	sb.WriteString("|---|" + strings.Repeat("---|", len(order)) + "\n")
	for _, cat := range HardCategories {
		var cells []string
		for _, n := range order {
			m := results[n].Summary[cat]
			cells = append(cells, fmt.Sprintf("%.2f / %.2f / %.2f", m.Recall5, m.MRR, m.Hit1))
		}
		sb.WriteString("| " + cat + " | " + strings.Join(cells, " | ") + " |\n")
	}
	return sb.String()
}
