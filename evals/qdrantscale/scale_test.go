//go:build qdrant

// Package qdrantscale compares the two vector backends at scale: the
// built-in SQLite index (exact brute-force cosine in process) and Qdrant
// (HNSW + selectivity-aware exact scan over HTTP), on synthetic clustered
// vectors, through the same index.Index interface the search engine uses. It
// reports ingest time, query latency (p50 / p95) and recall against the exact
// answer, for four filters: every project, four projects (20%), one project
// (5% of the memories) and one project plus one kind (1%). Results:
// evals/reports/qdrant-scale.md.
//
// Not part of the default test run (build tag qdrant, needs a real Qdrant):
//
//	docker run -d --rm --name quipu-qdrant-scale -p 127.0.0.1:16333:6333 qdrant/qdrant:v1.20.2-unprivileged
//	QUIPU_TEST_QDRANT_URL=http://127.0.0.1:16333 QUIPU_EVAL_QDRANT_SCALE=10000,100000 \
//	  go test -tags qdrant -run TestQdrantScale -v -timeout 2h ./evals/qdrantscale/
//
// QUIPU_EVAL_QDRANT_DIM overrides the dimension (default 768, the Gemini
// default) and QUIPU_EVAL_QDRANT_QUERIES the number of queries per filter
// (default 200).
package qdrantscale

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

const (
	projects = 20 // one project = 5% of the memories
	k        = 50 // search.Options.Candidates default
)

var kinds = []domain.MemoryKind{domain.KindFact, domain.KindPreference, domain.KindDecision, domain.KindProcedure, domain.KindNote}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

func TestQdrantScale(t *testing.T) {
	url := os.Getenv("QUIPU_TEST_QDRANT_URL")
	sizes := os.Getenv("QUIPU_EVAL_QDRANT_SCALE")
	if url == "" || sizes == "" {
		t.Skip("set QUIPU_TEST_QDRANT_URL and QUIPU_EVAL_QDRANT_SCALE (e.g. 10000,100000)")
	}
	var rows []string
	for _, s := range strings.Split(sizes, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n <= 0 {
			t.Fatalf("bad size %q", s)
		}
		rows = append(rows, runScale(t, url, os.Getenv("QUIPU_TEST_QDRANT_API_KEY"), n)...)
	}
	t.Logf("\n| n | backend | filter | p50 | p95 | recall@10 | recall@50 |\n|---|---|---|---|---|---|---|\n%s", strings.Join(rows, "\n"))
}

type query struct {
	vec      []float32
	filter   index.Filter
	projMask uint32 // 0: any project; bit i: project i allowed
	kind     int8   // -1: any
}

func runScale(t *testing.T, url, key string, n int) []string {
	ctx := context.Background()
	dim := envInt("QUIPU_EVAL_QDRANT_DIM", 768)
	nq := envInt("QUIPU_EVAL_QDRANT_QUERIES", 200)
	log := slog.New(slog.DiscardHandler)
	rng := rand.New(rand.NewPCG(59, uint64(n)))

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "scale.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Synthetic embeddings: clusters (topics) of unit vectors around random
	// centres, cosine to the centre about 0.7, like related memories.
	clusters := max(50, n/100)
	centres := make([][]float32, clusters)
	for i := range centres {
		centres[i] = randUnit(rng, dim, nil, 0)
	}
	vecs := make([][]float32, n)
	proj := make([]int32, n)
	kind := make([]int8, n)
	for i := range vecs {
		vecs[i] = randUnit(rng, dim, centres[rng.IntN(clusters)], 1.0)
		proj[i] = int32(rng.IntN(projects))
		kind[i] = int8(rng.IntN(len(kinds)))
	}

	// Memories (the index only stores vectors of active memories).
	start := time.Now()
	projectIDs := make([]string, projects)
	for i := range projectIDs {
		u := &domain.User{ID: domain.NewID(), Username: fmt.Sprintf("scale%02d", i), CreatedAt: domain.Now(), UpdatedAt: domain.Now()}
		if err := st.CreateUser(ctx, u, ""); err != nil {
			t.Fatal(err)
		}
		p := &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, OwnerUserID: u.ID, Name: fmt.Sprintf("p%02d", i),
			CreatedAt: domain.Now(), UpdatedAt: domain.Now()}
		if err := st.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
		projectIDs[i] = p.ID
	}
	ids := make([]string, n)
	hashes := make([]string, n)
	for lo := 0; lo < n; lo += 5000 {
		err := st.InTx(ctx, func(q *store.Q) error {
			for i := lo; i < min(lo+5000, n); i++ {
				content := fmt.Sprintf("synthetic memory %d", i)
				m := &domain.Memory{ID: domain.NewID(), ProjectID: projectIDs[proj[i]], Content: content, ContentHash: domain.ContentHash(content),
					Kind: kinds[kind[i]], Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustHuman,
					CreatedBy: domain.Actor{Type: domain.ActorUser}, Version: 1, CreatedAt: domain.Now(), UpdatedAt: domain.Now()}
				if err := q.InsertMemory(ctx, m); err != nil {
					return err
				}
				ids[i], hashes[i] = m.ID, m.ContentHash
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("n=%d dim=%d: %d memories inserted in %s", n, dim, n, time.Since(start).Round(time.Millisecond))

	model := provider.EmbeddingModel{Provider: "synthetic", Model: fmt.Sprintf("scale-%d", n), Dim: dim}
	sq := index.NewSQLite(st, log)
	space, err := sq.EnsureSpace(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	for lo := 0; lo < n; lo += 1000 {
		items := make([]index.Item, 0, 1000)
		for i := lo; i < min(lo+1000, n); i++ {
			items = append(items, index.Item{MemoryID: ids[i], ContentHash: hashes[i], Vector: vecs[i]})
		}
		if _, err := sq.Upsert(ctx, space.ID, items); err != nil {
			t.Fatal(err)
		}
	}
	sqliteIngest := time.Since(start)
	start = time.Now()
	if _, err := sq.Search(ctx, space.ID, vecs[0], index.Filter{ProjectIDs: projectIDs[:1]}, 1); err != nil {
		t.Fatal(err)
	}
	t.Logf("sqlite: %d vectors stored in %s, loaded into memory in %s", n, sqliteIngest.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))

	// Queries: perturbed stored vectors (a question near existing
	// memories), for four filters spanning broad, medium and narrow
	// selectivities.
	filters := []struct {
		name string
		mk   func(p int32, kd int8) (index.Filter, uint32, int8)
	}{
		{"all projects", func(int32, int8) (index.Filter, uint32, int8) {
			return index.Filter{ProjectIDs: projectIDs}, 0, -1
		}},
		{"4 projects (20%)", func(p int32, _ int8) (index.Filter, uint32, int8) {
			var ps []string
			var mask uint32
			for off := int32(0); off < 4; off++ {
				idx := (p + off) % projects
				ps = append(ps, projectIDs[idx])
				mask |= 1 << idx
			}
			return index.Filter{ProjectIDs: ps}, mask, -1
		}},
		{"1 project (5%)", func(p int32, _ int8) (index.Filter, uint32, int8) {
			return index.Filter{ProjectIDs: []string{projectIDs[p]}}, 1 << p, -1
		}},
		{"1 project + kind (1%)", func(p int32, kd int8) (index.Filter, uint32, int8) {
			return index.Filter{ProjectIDs: []string{projectIDs[p]}, Kinds: []string{string(kinds[kd])}}, 1 << p, kd
		}},
	}
	type exact struct{ top []string }
	queries := make([][]query, len(filters))
	truth := make([][]exact, len(filters))
	for fi, f := range filters {
		for qi := 0; qi < nq; qi++ {
			src := rng.IntN(n)
			fl, mask, kd := f.mk(proj[src], kind[src])
			q := query{vec: randUnit(rng, dim, vecs[src], 0.7), filter: fl, projMask: mask, kind: kd}
			queries[fi] = append(queries[fi], q)
			truth[fi] = append(truth[fi], exact{bruteForce(q, vecs, proj, kind, ids)})
		}
	}

	var rows []string
	measure := func(backend string, x index.Index) {
		for fi, f := range filters {
			var lat []time.Duration
			var r10, r50 float64
			for qi, q := range queries[fi] {
				start := time.Now()
				hits, err := x.Search(ctx, space.ID, q.vec, q.filter, k)
				lat = append(lat, time.Since(start))
				if err != nil {
					t.Fatal(err)
				}
				got := make([]string, len(hits))
				for i, h := range hits {
					got[i] = h.MemoryID
				}
				want := truth[fi][qi].top
				r10 += recall(got, want, 10)
				r50 += recall(got, want, k)
			}
			p50, p95 := percentile(lat, 50), percentile(lat, 95)
			row := fmt.Sprintf("| %d | %s | %s | %s | %s | %.3f | %.3f |", n, backend, f.name, ms(p50), ms(p95),
				r10/float64(len(queries[fi])), r50/float64(len(queries[fi])))
			t.Log(row)
			rows = append(rows, row)
		}
	}
	measure("sqlite", sq)
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("go heap in use after sqlite search: %d MiB (vectors alone: %d MiB)", mem.HeapInuse>>20, n*dim*4>>20)

	// Qdrant: the backend switch uploads the vectors from SQLite (the
	// migration path), then Qdrant builds the HNSW graph in the background.
	prefix := fmt.Sprintf("quipu_scale_%d", time.Now().UnixNano())
	baseCfg := config.Default("").Index
	baseCfg.Backend = "qdrant"
	baseCfg.QdrantURL = url
	baseCfg.QdrantKey = key
	baseCfg.QdrantPrefix = prefix

	qx, err := index.Open(st, baseCfg, log)
	if err != nil {
		t.Fatal(err)
	}
	qd := qx.(*index.Qdrant)
	defer func() {
		_, _ = st.Exec(ctx, `UPDATE embedding_spaces SET status = 'retired'`)
		if _, _, err := qx.Prune(ctx); err != nil {
			t.Logf("cleanup: %v", err)
		}
	}()
	start = time.Now()
	if _, err := qx.EnsureSpace(ctx, model); err != nil {
		t.Fatal(err)
	}
	upload := time.Since(start)
	start = time.Now()
	// Wait until the optimizers are done: status green and the number of
	// HNSW-indexed vectors stable. Segments below Qdrant's indexing
	// threshold stay unindexed and are searched exhaustively.
	var info *index.CollectionInfo
	stable := 0
	for {
		prev := info
		info, err = qd.Collection(ctx, model)
		if err != nil {
			t.Fatal(err)
		}
		if info.Status == "green" && prev != nil && prev.Indexed == info.Indexed {
			stable++
		} else {
			stable = 0
		}
		if stable >= 3 {
			break
		}
		if time.Since(start) > 30*time.Minute {
			t.Fatalf("qdrant still indexing: %+v", info)
		}
		time.Sleep(2 * time.Second)
	}
	t.Logf("qdrant: %d vectors moved from SQLite in %s (payload indexes %v), HNSW ready %s later (%d of %d indexed)",
		info.Points, upload.Round(time.Millisecond), info.PayloadIndexes, time.Since(start).Round(time.Second), info.Indexed, info.Points)

	// Measure default config (auto hnsw_ef + exact<=10k) and HNSW-only
	// profiles on the same built collection for an apples-to-apples view.
	measure("qdrant (default)", qx)
	for _, prof := range []struct {
		name  string
		ef    int
		exact int
	}{
		{"qdrant (ef=100, exact=0)", 100, 0},
		{"qdrant (ef=256, exact=0)", 256, 0},
		{"qdrant (auto ef, exact=0)", 0, 0},
	} {
		cfg := baseCfg
		cfg.QdrantHNSWEf = prof.ef
		cfg.QdrantExactThreshold = prof.exact
		px, err := index.Open(st, cfg, log)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := px.EnsureSpace(ctx, model); err != nil {
			t.Fatal(err)
		}
		measure(prof.name, px)
	}
	return rows
}

// bruteForce is the exact answer: the k nearest vectors that pass the
// filter, computed here independently of both backends.
func bruteForce(q query, vecs [][]float32, proj []int32, kind []int8, ids []string) []string {
	type sc struct {
		i int
		s float32
	}
	var all []sc
	for i, v := range vecs {
		if q.projMask != 0 && q.projMask&(1<<proj[i]) == 0 {
			continue
		}
		if q.kind >= 0 && kind[i] != q.kind {
			continue
		}
		var d float32
		for j := range v {
			d += v[j] * q.vec[j]
		}
		all = append(all, sc{i, d})
	}
	sort.Slice(all, func(a, b int) bool { return all[a].s > all[b].s })
	out := make([]string, 0, k)
	for _, s := range all[:min(k, len(all))] {
		out = append(out, ids[s.i])
	}
	return out
}

// recall is |got[:n] ∩ want[:n]| / |want[:n]|.
func recall(got, want []string, n int) float64 {
	want = want[:min(n, len(want))]
	if len(want) == 0 {
		return 1
	}
	got = got[:min(n, len(got))]
	hit := 0
	for _, id := range want {
		if slices.Contains(got, id) {
			hit++
		}
	}
	return float64(hit) / float64(len(want))
}

func randUnit(rng *rand.Rand, dim int, centre []float32, spread float64) []float32 {
	v := make([]float32, dim)
	scale := 1.0
	if centre != nil {
		scale = spread / math.Sqrt(float64(dim))
	}
	for j := range v {
		v[j] = float32(rng.NormFloat64() * scale)
		if centre != nil {
			v[j] += centre[j]
		}
	}
	return provider.Normalize(v)
}

func percentile(d []time.Duration, p int) time.Duration {
	s := slices.Clone(d)
	slices.Sort(s)
	return s[min(len(s)-1, len(s)*p/100)]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.2f ms", float64(d.Microseconds())/1000) }
