package index_test

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

type env struct {
	st    *store.Store
	idx   *index.SQLite
	projA string
	projB string
	mems  map[string]*domain.Memory
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "q.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &env{st: st, idx: index.NewSQLite(st, slog.New(slog.DiscardHandler)), mems: map[string]*domain.Memory{}}
}

// insert writes a memory row directly (the index only needs memories rows).
func (e *env) insert(t *testing.T, project, content string) *domain.Memory {
	t.Helper()
	return e.insertQ(t, e.st.Q, project, content)
}

func (e *env) insertQ(t *testing.T, q *store.Q, project, content string) *domain.Memory {
	t.Helper()
	ctx := context.Background()
	if e.projA == "" {
		for _, name := range []string{"a", "b"} {
			u := &domain.User{ID: domain.NewID(), Username: "u" + name, CreatedAt: domain.Now(), UpdatedAt: domain.Now()}
			if err := e.st.CreateUser(ctx, u, ""); err != nil {
				t.Fatal(err)
			}
			p := &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, OwnerUserID: u.ID, Name: name,
				CreatedAt: domain.Now(), UpdatedAt: domain.Now()}
			if err := e.st.CreateProject(ctx, p); err != nil {
				t.Fatal(err)
			}
			if name == "a" {
				e.projA = p.ID
			} else {
				e.projB = p.ID
			}
		}
	}
	if project == "a" {
		project = e.projA
	} else if project == "b" {
		project = e.projB
	}
	m := &domain.Memory{ID: domain.NewID(), ProjectID: project, Content: content, ContentHash: domain.ContentHash(content),
		Kind: domain.KindFact, Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustHuman,
		CreatedBy: domain.Actor{Type: domain.ActorUser}, Version: 1, CreatedAt: domain.Now(), UpdatedAt: domain.Now()}
	if err := q.InsertMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	e.mems[m.ID] = m
	return m
}

func unit(v ...float32) []float32 { return provider.Normalize(v) }

var modelA = provider.EmbeddingModel{Provider: "gemini", Model: "m", Dim: 3}
var modelB = provider.EmbeddingModel{Provider: "openai", Model: "m", Dim: 3}

func TestSpaceLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if s, err := e.idx.Active(ctx); err != nil || s != nil {
		t.Fatalf("active on empty: %v %v", s, err)
	}
	a, err := e.idx.EnsureSpace(ctx, modelA)
	if err != nil || a.Status != index.SpaceActive || a.ActivatedAt == nil {
		t.Fatalf("first space must be active: %+v %v", a, err)
	}
	again, _ := e.idx.EnsureSpace(ctx, modelA)
	if again.ID != a.ID {
		t.Error("EnsureSpace not idempotent")
	}
	b, _ := e.idx.EnsureSpace(ctx, modelB)
	if b.Status != index.SpaceBuilding {
		t.Fatalf("second space must be building: %+v", b)
	}
	m := e.insert(t, "a", "x")
	if _, err := e.idx.Upsert(ctx, a.ID, []index.Item{{MemoryID: m.ID, ContentHash: m.ContentHash, Vector: unit(1, 0, 0)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.idx.Upsert(ctx, b.ID, []index.Item{{MemoryID: m.ID, ContentHash: m.ContentHash, Vector: unit(0, 1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.idx.Activate(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	spaces, _ := e.idx.Spaces(ctx)
	if len(spaces) != 2 || spaces[0].Status != index.SpaceRetired || spaces[1].Status != index.SpaceActive || spaces[0].Vectors != 1 {
		t.Fatalf("spaces = %+v", spaces)
	}
	// Switching back to A reuses its (retired) vectors as a building space.
	a2, _ := e.idx.EnsureSpace(ctx, modelA)
	if a2.ID != a.ID || a2.Status != index.SpaceBuilding {
		t.Errorf("reuse retired: %+v", a2)
	}
	if err := e.idx.Retire(ctx, a2.ID); err != nil {
		t.Fatal(err)
	}
	ns, nv, err := e.idx.Prune(ctx)
	if err != nil || ns != 1 || nv != 1 {
		t.Errorf("prune = %d %d %v", ns, nv, err)
	}
	if s, _ := e.idx.Lookup(ctx, modelA); s != nil {
		t.Error("pruned space still present")
	}
	if act, _ := e.idx.Active(ctx); act == nil || act.ID != b.ID {
		t.Errorf("active = %+v", act)
	}
	if _, err := e.idx.EnsureSpace(ctx, provider.EmbeddingModel{Provider: "x"}); err == nil {
		t.Error("invalid model accepted")
	}
}

func TestUpsertSearchDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s, _ := e.idx.EnsureSpace(ctx, modelA)
	m1 := e.insert(t, "a", "one")
	m2 := e.insert(t, "a", "two")
	m3 := e.insert(t, "b", "three")
	stale := e.insert(t, "a", "stale")
	items := []index.Item{
		{MemoryID: m1.ID, ContentHash: m1.ContentHash, Vector: unit(1, 0, 0)},
		{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(1, 1, 0)},
		{MemoryID: m3.ID, ContentHash: m3.ContentHash, Vector: unit(1, 0, 0)},
		// Content changed since embedding: skipped.
		{MemoryID: stale.ID, ContentHash: "old-hash", Vector: unit(1, 0, 0)},
		// Unknown memory: skipped.
		{MemoryID: "nope", ContentHash: "h", Vector: unit(1, 0, 0)},
	}
	n, err := e.idx.Upsert(ctx, s.ID, items)
	if err != nil || n != 3 {
		t.Fatalf("upsert = %d %v", n, err)
	}
	if _, err := e.idx.Upsert(ctx, s.ID, []index.Item{{MemoryID: m1.ID, ContentHash: m1.ContentHash, Vector: []float32{1, 0}}}); err == nil {
		t.Error("wrong dimension accepted")
	}
	q := unit(1, 0.1, 0)
	hits, err := e.idx.Search(ctx, s.ID, q, index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].MemoryID != m1.ID || hits[1].MemoryID != m2.ID || hits[0].Score < hits[1].Score {
		t.Fatalf("hits = %+v", hits)
	}
	if math.Abs(float64(hits[0].Score)-0.995) > 0.01 {
		t.Errorf("score = %v", hits[0].Score)
	}
	if hits, _ := e.idx.Search(ctx, s.ID, q, index.Filter{}, 10); len(hits) != 0 {
		t.Error("empty project filter must match nothing")
	}
	if hits, _ := e.idx.Search(ctx, s.ID, q, index.Filter{ProjectIDs: []string{e.projA, e.projB}}, 1); len(hits) != 1 {
		t.Errorf("k=1: %+v", hits)
	}
	// Updating a vector in place (loaded space) and reloading from disk agree.
	if _, err := e.idx.Upsert(ctx, s.ID, []index.Item{{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(0, 0, 1)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.idx.Delete(ctx, []string{m1.ID}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []*index.SQLite{e.idx, index.NewSQLite(e.st, nil)} {
		hits, _ := x.Search(ctx, s.ID, unit(0, 0, 1), index.Filter{ProjectIDs: []string{e.projA, e.projB}}, 10)
		if len(hits) != 2 || hits[0].MemoryID != m2.ID || hits[1].MemoryID != m3.ID {
			t.Errorf("after update/delete: %+v", hits)
		}
	}
	h, _ := e.idx.Hashes(ctx, s.ID, []string{m2.ID, m1.ID})
	if len(h) != 1 || h[m2.ID] != m2.ContentHash {
		t.Errorf("hashes = %v", h)
	}
	// Non-active memories are not indexed.
	if _, err := e.st.Exec(ctx, `UPDATE memories SET status = 'archived' WHERE id = ?`, m1.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.idx.Upsert(ctx, s.ID, []index.Item{{MemoryID: m1.ID, ContentHash: m1.ContentHash, Vector: unit(1, 0, 0)}}); n != 0 {
		t.Error("archived memory indexed")
	}
	// Purging a memory cascades to its vectors.
	if err := e.st.PurgeMemory(ctx, m3.ID); err != nil {
		t.Fatal(err)
	}
	if h, _ := index.NewSQLite(e.st, nil).Hashes(ctx, s.ID, nil); len(h) != 1 {
		t.Errorf("after purge: %v", h)
	}
}

func TestBruteForceMatchesSort(t *testing.T) {
	defer index.SetChunkSize(256)()
	e := newEnv(t)
	ctx := context.Background()
	dim := 16
	s, err := e.idx.EnsureSpace(ctx, provider.EmbeddingModel{Provider: "p", Model: "m", Dim: dim})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	vecs := map[string][]float32{}
	var items []index.Item
	e.insert(t, "a", "seed") // creates the projects outside the transaction
	err = e.st.InTx(ctx, func(q *store.Q) error {
		for i := 0; i < 2000; i++ { // several chunks: exercises the parallel scan
			proj := "a"
			if i%3 == 0 {
				proj = "b"
			}
			m := e.insertQ(t, q, proj, fmt.Sprintf("memory %d", i))
			v := make([]float32, dim)
			for j := range v {
				v[j] = float32(rng.NormFloat64())
			}
			provider.Normalize(v)
			vecs[m.ID] = v
			items = append(items, index.Item{MemoryID: m.ID, ContentHash: m.ContentHash, Vector: v})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.idx.Upsert(ctx, s.ID, items); err != nil {
		t.Fatal(err)
	}
	q := make([]float32, dim)
	for j := range q {
		q[j] = float32(rng.NormFloat64())
	}
	provider.Normalize(q)
	type sc struct {
		id string
		s  float32
	}
	var want []sc
	for id, v := range vecs {
		if e.mems[id].ProjectID != e.projA {
			continue
		}
		var d float32
		for j := range v {
			d += v[j] * q[j]
		}
		want = append(want, sc{id, d})
	}
	sort.Slice(want, func(i, j int) bool { return want[i].s > want[j].s })

	var wg sync.WaitGroup
	for r := 0; r < 4; r++ { // concurrent readers
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits, err := e.idx.Search(ctx, s.ID, q, index.Filter{ProjectIDs: []string{e.projA}}, 20)
			if err != nil || len(hits) != 20 {
				t.Errorf("%v %d", err, len(hits))
				return
			}
			for i, h := range hits {
				if h.MemoryID != want[i].id || math.Abs(float64(h.Score-want[i].s)) > 1e-4 {
					t.Errorf("rank %d: got %s %v want %s %v", i, h.MemoryID, h.Score, want[i].id, want[i].s)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestOpenBackends(t *testing.T) {
	if _, err := index.Open(nil, config.IndexConfig{Backend: "qdrant"}, nil); err == nil {
		t.Error("qdrant without qdrant_url must be refused")
	}
}

func TestSQLiteSyncMetadata(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s, _ := e.idx.EnsureSpace(ctx, modelA)
	m := e.insert(t, "a", "moving")
	if _, err := e.idx.Upsert(ctx, s.ID, []index.Item{{MemoryID: m.ID, ContentHash: m.ContentHash, Vector: unit(1, 0, 0)}}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := e.idx.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); len(hits) != 1 {
		t.Fatalf("before move: %+v", hits)
	}
	if _, err := e.st.Exec(ctx, `UPDATE memories SET project_id = ? WHERE id = ?`, e.projB, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.idx.SyncMetadata(ctx, s.ID, []string{m.ID, "unknown"}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []*index.SQLite{e.idx, index.NewSQLite(e.st, nil)} { // loaded and reloaded
		if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); len(hits) != 0 {
			t.Errorf("old project still matches: %+v", hits)
		}
		if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projB}}, 10); len(hits) != 1 || hits[0].MemoryID != m.ID {
			t.Errorf("new project: %+v", hits)
		}
	}
}
