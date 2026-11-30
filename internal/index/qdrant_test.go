package index_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
)

// fakeQdrant implements the subset of the Qdrant REST API the backend uses,
// in memory (cosine distance, payload filter on project_id).
type fakeQdrant struct {
	mu   sync.Mutex
	key  string
	cols map[string]*fakeCollection
}

type fakeCollection struct {
	dim    int
	points map[string]fakePoint
}

type fakePoint struct {
	vec     []float32
	payload map[string]any
}

func newFakeQdrant(t *testing.T, key string) string {
	f := &fakeQdrant{key: key, cols: map[string]*fakeCollection{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *fakeQdrant) reply(w http.ResponseWriter, status int, result any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status/100 != 2 {
		json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"error": fmt.Sprint(result)}})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"result": result, "status": "ok"})
}

func (f *fakeQdrant) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.key != "" && r.Header.Get("api-key") != f.key {
		f.reply(w, 403, "bad api key")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "collections" {
		f.reply(w, 404, "no route")
		return
	}
	name := parts[1]
	col := f.cols[name]
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	rest := strings.Join(parts[2:], "/")
	if col == nil && !(rest == "" && r.Method == http.MethodPut) {
		f.reply(w, 404, "Collection `"+name+"` doesn't exist!")
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		f.reply(w, 200, map[string]any{"status": "green", "points_count": len(col.points)})
	case rest == "" && r.Method == http.MethodPut:
		var v struct {
			Size int `json:"size"`
		}
		json.Unmarshal(body["vectors"], &v)
		f.cols[name] = &fakeCollection{dim: v.Size, points: map[string]fakePoint{}}
		f.reply(w, 200, true)
	case rest == "" && r.Method == http.MethodDelete:
		delete(f.cols, name)
		f.reply(w, 200, true)
	case rest == "index":
		f.reply(w, 200, map[string]any{"status": "completed"})
	case rest == "points" && r.Method == http.MethodPut:
		var pts []struct {
			ID      string         `json:"id"`
			Vector  []float32      `json:"vector"`
			Payload map[string]any `json:"payload"`
		}
		json.Unmarshal(body["points"], &pts)
		for _, p := range pts {
			if len(p.Vector) != col.dim {
				f.reply(w, 400, "wrong vector dimension")
				return
			}
			col.points[p.ID] = fakePoint{vec: provider.Normalize(append([]float32(nil), p.Vector...)), payload: p.Payload}
		}
		f.reply(w, 200, map[string]any{"status": "completed"})
	case rest == "points/delete":
		var ids []string
		json.Unmarshal(body["points"], &ids)
		for _, id := range ids {
			delete(col.points, id)
		}
		f.reply(w, 200, map[string]any{"status": "completed"})
	case rest == "points/scroll":
		var out []map[string]any
		ids := make([]string, 0, len(col.points))
		for id := range col.points {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			out = append(out, map[string]any{"id": id, "payload": col.points[id].payload})
		}
		f.reply(w, 200, map[string]any{"points": out, "next_page_offset": nil})
	case rest == "points/search":
		var vec []float32
		var limit int
		json.Unmarshal(body["vector"], &vec)
		json.Unmarshal(body["limit"], &limit)
		var filter struct {
			Must []struct {
				Match struct {
					Any []string `json:"any"`
				} `json:"match"`
			} `json:"must"`
		}
		json.Unmarshal(body["filter"], &filter)
		allowed := map[string]bool{}
		for _, m := range filter.Must {
			for _, p := range m.Match.Any {
				allowed[p] = true
			}
		}
		q := provider.Normalize(append([]float32(nil), vec...))
		type hit struct {
			id    string
			score float32
		}
		var hits []hit
		for id, p := range col.points {
			if !allowed[fmt.Sprint(p.payload["project_id"])] {
				continue
			}
			var d float32
			for i := range q {
				d += q[i] * p.vec[i]
			}
			hits = append(hits, hit{id, d})
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
		if len(hits) > limit {
			hits = hits[:limit]
		}
		var out []map[string]any
		for _, h := range hits {
			out = append(out, map[string]any{"id": h.id, "score": h.score,
				"payload": map[string]any{"memory_id": col.points[h.id].payload["memory_id"]}})
		}
		f.reply(w, 200, out)
	default:
		f.reply(w, 404, "no route "+r.Method+" "+r.URL.Path)
	}
}

func TestQdrantFake(t *testing.T) {
	url := newFakeQdrant(t, "secret-test-key")
	runQdrantSuite(t, url, "secret-test-key", "quipu")
}

func TestQdrantNaming(t *testing.T) {
	if got := index.CollectionName("quipu", provider.EmbeddingModel{Provider: "gemini", Model: "gemini-embedding-2", Dim: 768}); got != "quipu__gemini_gemini_embedding_2__768" {
		t.Errorf("name = %s", got)
	}
	if got := index.CollectionName("quipu", provider.EmbeddingModel{Provider: "openai", Model: "Text/Embedding 3.small", Dim: 1536}); got != "quipu__openai_text_embedding_3_small__1536" {
		t.Errorf("name = %s", got)
	}
	if _, err := index.Open(nil, config.IndexConfig{Backend: "qdrant"}, nil); err == nil {
		t.Error("qdrant without url accepted")
	}
	if _, err := index.NewQdrant(nil, index.QdrantOptions{URL: "localhost:6333"}, nil); err == nil {
		t.Error("url without scheme accepted")
	}
}

// runQdrantSuite exercises the Qdrant backend against a server (the fake,
// or a real Qdrant with -tags qdrant).
func runQdrantSuite(t *testing.T, url, key, prefix string) {
	e := newEnv(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	cfg := config.IndexConfig{Backend: "qdrant", QdrantURL: url, QdrantKey: key, QdrantPrefix: prefix}
	open := func() index.Index {
		t.Helper()
		x, err := index.Open(e.st, cfg, log)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	x := open()

	// Vectors written by the sqlite backend first are moved, not re-embedded.
	sa, err := e.idx.EnsureSpace(ctx, modelA)
	if err != nil {
		t.Fatal(err)
	}
	m1 := e.insert(t, "a", "one")
	m2 := e.insert(t, "a", "two")
	m3 := e.insert(t, "b", "three")
	if _, err := e.idx.Upsert(ctx, sa.ID, []index.Item{{MemoryID: m1.ID, ContentHash: m1.ContentHash, Vector: unit(1, 0, 0)}}); err != nil {
		t.Fatal(err)
	}
	s, err := x.EnsureSpace(ctx, modelA)
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != sa.ID || s.Status != index.SpaceActive {
		t.Fatalf("space = %+v", s)
	}
	if h, _ := x.Hashes(ctx, s.ID, nil); len(h) != 1 || h[m1.ID] != m1.ContentHash {
		t.Fatalf("moved hashes = %v", h)
	}
	n, err := x.Upsert(ctx, s.ID, []index.Item{
		{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(1, 1, 0)},
		{MemoryID: m3.ID, ContentHash: m3.ContentHash, Vector: unit(1, 0, 0)},
		{MemoryID: "nope", ContentHash: "h", Vector: unit(1, 0, 0)},
		{MemoryID: m1.ID, ContentHash: "old-hash", Vector: unit(0, 0, 1)}, // content changed: skipped
	})
	if err != nil || n != 2 {
		t.Fatalf("upsert = %d %v", n, err)
	}
	if _, err := x.Upsert(ctx, s.ID, []index.Item{{MemoryID: m1.ID, ContentHash: m1.ContentHash, Vector: []float32{1, 0}}}); err == nil {
		t.Error("wrong dimension accepted")
	}
	hits, err := x.Search(ctx, s.ID, unit(1, 0.1, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].MemoryID != m1.ID || hits[1].MemoryID != m2.ID || math.Abs(float64(hits[0].Score)-0.995) > 0.01 {
		t.Fatalf("hits = %+v", hits)
	}
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{}, 10); len(hits) != 0 {
		t.Error("empty filter must match nothing")
	}
	if err := x.Delete(ctx, []string{m1.ID}); err != nil {
		t.Fatal(err)
	}
	hits, _ = x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB}}, 10)
	if len(hits) != 2 {
		t.Errorf("after delete: %+v", hits)
	}
	spaces, _ := x.Spaces(ctx)
	if len(spaces) != 1 || spaces[0].Vectors != 2 {
		t.Errorf("spaces = %+v", spaces)
	}

	// Model switch: building space, activate, prune drops the collection.
	b, err := x.EnsureSpace(ctx, modelB)
	if err != nil || b.Status != index.SpaceBuilding {
		t.Fatalf("second space = %+v %v", b, err)
	}
	if _, err := x.Upsert(ctx, b.ID, []index.Item{{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(0, 1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if err := x.Activate(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	ns, nv, err := x.Prune(ctx)
	if err != nil || ns != 1 || nv != 2 {
		t.Errorf("prune = %d %d %v", ns, nv, err)
	}
	hits, _ = x.Search(ctx, b.ID, unit(0, 1, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if len(hits) != 1 || hits[0].MemoryID != m2.ID {
		t.Errorf("new space hits = %+v", hits)
	}

	// A wiped collection: bookkeeping rows are dropped on reconcile so that
	// reindex re-embeds.
	if h, _ := x.Hashes(ctx, b.ID, nil); len(h) != 1 {
		t.Fatalf("hashes before wipe = %v", h)
	}
	req, _ := http.NewRequest(http.MethodDelete, url+"/collections/"+index.CollectionName(prefix, modelB), nil)
	req.Header.Set("api-key", key)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode/100 != 2 {
		t.Fatalf("wipe: %v %v", resp, err)
	}
	x = open()
	if _, err := x.EnsureSpace(ctx, modelB); err != nil {
		t.Fatal(err)
	}
	if h, _ := x.Hashes(ctx, b.ID, nil); len(h) != 0 {
		t.Errorf("hashes after wipe = %v", h)
	}

	// Back to the sqlite backend: rows without vectors are dropped.
	if _, err := x.Upsert(ctx, b.ID, []index.Item{{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(0, 1, 0)}}); err != nil {
		t.Fatal(err)
	}
	sq, err := index.Open(e.st, config.IndexConfig{Backend: "sqlite"}, log)
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := sq.Hashes(ctx, b.ID, nil); len(h) != 0 {
		t.Errorf("sqlite backend kept qdrant rows: %v", h)
	}
	// Clean up collections (real server).
	for _, m := range []provider.EmbeddingModel{modelA, modelB} {
		req, _ := http.NewRequest(http.MethodDelete, url+"/collections/"+index.CollectionName(prefix, m), nil)
		req.Header.Set("api-key", key)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}
