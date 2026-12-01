package index_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
)

// fakeQdrant implements the subset of the Qdrant REST API the backend uses,
// in memory (cosine distance, "must" filters of "match any" conditions,
// set_payload batches that fail with 404 on a missing point like Qdrant).
type fakeQdrant struct {
	mu           sync.Mutex
	key          string
	cols         map[string]*fakeCollection
	searchParams []map[string]any // recorded per points/search call (nil when omitted)
}

type fakeCollection struct {
	dim     int
	points  map[string]fakePoint
	indexes map[string]bool
}

type fakePoint struct {
	vec     []float32
	payload map[string]any
}

func newFakeQdrantServer(t *testing.T, key string) (*fakeQdrant, string) {
	f := &fakeQdrant{key: key, cols: map[string]*fakeCollection{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func newFakeQdrant(t *testing.T, key string) string {
	_, u := newFakeQdrantServer(t, key)
	return u
}

func (f *fakeQdrant) lastSearchParams() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.searchParams) == 0 {
		return nil
	}
	return f.searchParams[len(f.searchParams)-1]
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
	if r.URL.Path == "/" {
		// Not wrapped in "result", like Qdrant.
		json.NewEncoder(w).Encode(map[string]any{"title": "fake qdrant", "version": "0.0.0-fake"})
		return
	}
	if r.URL.Path == "/collections" {
		f.reply(w, 200, map[string]any{"collections": []any{}})
		return
	}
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
		schema := map[string]any{}
		for k := range col.indexes {
			schema[k] = map[string]any{"data_type": "keyword"}
		}
		f.reply(w, 200, map[string]any{"status": "green", "points_count": len(col.points), "indexed_vectors_count": 0,
			"payload_schema": schema, "config": map[string]any{"params": map[string]any{"vectors": map[string]any{"size": col.dim, "distance": "Cosine"}}}})
	case rest == "" && r.Method == http.MethodPut:
		var v struct {
			Size int `json:"size"`
		}
		json.Unmarshal(body["vectors"], &v)
		f.cols[name] = &fakeCollection{dim: v.Size, points: map[string]fakePoint{}, indexes: map[string]bool{}}
		f.reply(w, 200, true)
	case rest == "" && r.Method == http.MethodDelete:
		delete(f.cols, name)
		f.reply(w, 200, true)
	case rest == "index":
		var field string
		json.Unmarshal(body["field_name"], &field)
		col.indexes[field] = true
		f.reply(w, 200, map[string]any{"status": "completed"})
	case strings.HasPrefix(rest, "index/") && r.Method == http.MethodDelete:
		delete(col.indexes, strings.TrimPrefix(rest, "index/"))
		f.reply(w, 200, map[string]any{"status": "completed"})
	case rest == "points/payload" && r.Method == http.MethodPut: // overwrite
		var ids []string
		var payload map[string]any
		json.Unmarshal(body["points"], &ids)
		json.Unmarshal(body["payload"], &payload)
		for _, id := range ids {
			p := col.points[id]
			p.payload = payload
			col.points[id] = p
		}
		f.reply(w, 200, map[string]any{"status": "completed"})
	case rest == "points/batch":
		var ops []struct {
			SetPayload struct {
				Payload map[string]any `json:"payload"`
				Points  []string       `json:"points"`
			} `json:"set_payload"`
		}
		json.Unmarshal(body["operations"], &ops)
		for _, op := range ops {
			for _, id := range op.SetPayload.Points {
				p, ok := col.points[id]
				if !ok {
					f.reply(w, 404, "Not found: No point with id "+id+" found")
					return
				}
				for k, v := range op.SetPayload.Payload {
					p.payload[k] = v
				}
			}
		}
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
		var withVector bool
		json.Unmarshal(body["with_vector"], &withVector)
		for _, id := range ids {
			pt := map[string]any{"id": id, "payload": col.points[id].payload}
			if withVector {
				pt["vector"] = col.points[id].vec
			}
			out = append(out, pt)
		}
		f.reply(w, 200, map[string]any{"points": out, "next_page_offset": nil})
	case rest == "points/search":
		var params map[string]any
		if raw, ok := body["params"]; ok {
			_ = json.Unmarshal(raw, &params)
		}
		f.searchParams = append(f.searchParams, params)
		var vec []float32
		var limit int
		json.Unmarshal(body["vector"], &vec)
		json.Unmarshal(body["limit"], &limit)
		var filter struct {
			Must []struct {
				Key   string `json:"key"`
				Match struct {
					Any []string `json:"any"`
				} `json:"match"`
			} `json:"must"`
		}
		json.Unmarshal(body["filter"], &filter)
		matches := func(p fakePoint) bool {
			for _, m := range filter.Must {
				if !slices.Contains(m.Match.Any, fmt.Sprint(p.payload[m.Key])) {
					return false
				}
			}
			return true
		}
		q := provider.Normalize(append([]float32(nil), vec...))
		type hit struct {
			id    string
			score float32
		}
		var hits []hit
		for id, p := range col.points {
			if !matches(p) {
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

// qdrantCall sends a raw request to the Qdrant REST API.
func qdrantCall(t *testing.T, url, key, method, path string, body any) {
	t.Helper()
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	req, _ := http.NewRequest(method, url+path, rd)
	req.Header.Set("api-key", key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("%s %s: HTTP %d", method, path, resp.StatusCode)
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
	if _, err := index.NewQdrant(nil, index.QdrantOptions{URL: "http://127.0.0.1:6333", HNSWEf: -1}, nil); err == nil {
		t.Error("negative hnsw_ef accepted")
	}
	if _, err := index.NewQdrant(nil, index.QdrantOptions{URL: "http://127.0.0.1:6333", ExactThreshold: -1}, nil); err == nil {
		t.Error("negative exact_threshold accepted")
	}
}

func TestQdrantSearchParams(t *testing.T) {
	fk, url := newFakeQdrantServer(t, "")
	e := newEnv(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)

	open := func(ef, exact int) index.Index {
		t.Helper()
		x, err := index.Open(e.st, config.IndexConfig{
			Backend:              "qdrant",
			QdrantURL:            url,
			QdrantPrefix:         "quipu",
			QdrantHNSWEf:         ef,
			QdrantExactThreshold: exact,
		}, log)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}

	assertParams := func(label string, want map[string]any) {
		t.Helper()
		got := fk.lastSearchParams()
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(want)
		if string(gb) != string(wb) {
			t.Errorf("%s: params = %s, want %s", label, gb, wb)
		}
	}

	// Start with memories only in project A (projA = 100% of space).
	m1 := e.insert(t, "a", "one")
	m2 := e.insert(t, "a", "two")
	x := open(0, config.DefaultQdrantExactThreshold)
	s, err := x.EnsureSpace(ctx, modelA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.Upsert(ctx, s.ID, []index.Item{
		{MemoryID: m1.ID, ContentHash: m1.ContentHash, Vector: unit(1, 0, 0)},
		{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(0, 1, 0)},
	}); err != nil {
		t.Fatal(err)
	}

	// Single project holds 100% of vectors: broad search omits params.
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("all vectors in one project", nil)

	// Add a memory to project B: now projA is a narrowed subset (2 of 3 <= 10000).
	m3 := e.insert(t, "b", "three")
	if _, err := x.Upsert(ctx, s.ID, []index.Item{
		{MemoryID: m3.ID, ContentHash: m3.ContentHash, Vector: unit(0, 0, 1)},
	}); err != nil {
		t.Fatal(err)
	}

	// Narrowed project <= exactThreshold uses exact scan.
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("narrowed subset <= exact threshold", map[string]any{"exact": true})

	// All projects (including duplicate IDs): broad search omits params.
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB, e.projA}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("all projects with duplicate id", nil)

	// All projects + kind filter: narrowed! With total=3 <= 10000 uses exact.
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB}, Kinds: []string{"fact"}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("all projects + kind <= exact threshold", map[string]any{"exact": true})

	// Narrowed subset > exactThreshold (threshold=1, projA has 2): auto-raised hnsw_ef.
	xLowExact := open(0, 1)
	if _, err := xLowExact.EnsureSpace(ctx, modelA); err != nil {
		t.Fatal(err)
	}
	if _, err := xLowExact.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("narrowed > exact threshold (k=50)", map[string]any{"hnsw_ef": 512})

	// Large k scales auto-raised hnsw_ef to 4*k.
	if _, err := xLowExact.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 200); err != nil {
		t.Fatal(err)
	}
	assertParams("narrowed > exact threshold (k=200)", map[string]any{"hnsw_ef": 800})

	// All projects + kind filter when total=3 > exactThreshold=1: auto-raised hnsw_ef.
	if _, err := xLowExact.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB}, Kinds: []string{"fact"}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("all projects + kind > exact threshold", map[string]any{"hnsw_ef": 512})

	// Exact disabled (0) + auto hnsw_ef (0): broad omits params, narrowed raises hnsw_ef.
	xNoExact := open(0, 0)
	if _, err := xNoExact.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("exact=0 broad", nil)
	if _, err := xNoExact.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("exact=0 narrowed", map[string]any{"hnsw_ef": 512})

	// Explicit hnsw_ef is always sent on HNSW searches (both broad and narrowed).
	xExplicit := open(256, 0)
	if _, err := xExplicit.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("explicit hnsw_ef broad", map[string]any{"hnsw_ef": 256})
	if _, err := xExplicit.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("explicit hnsw_ef narrowed", map[string]any{"hnsw_ef": 256})

	// Explicit hnsw_ef with exactThreshold enabled: broad uses explicit ef, narrow <= threshold uses exact.
	xBoth := open(256, config.DefaultQdrantExactThreshold)
	if _, err := xBoth.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA, e.projB}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("explicit hnsw_ef + exact: broad", map[string]any{"hnsw_ef": 256})
	if _, err := xBoth.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 50); err != nil {
		t.Fatal(err)
	}
	assertParams("explicit hnsw_ef + exact: narrowed", map[string]any{"exact": true})

	// Cache invalidation on SyncMetadata: moving m3 into projA makes projA 100% of space.
	if _, err := e.st.Exec(ctx, `UPDATE memories SET project_id = ? WHERE id = ?`, e.projA, m3.ID); err != nil {
		t.Fatal(err)
	}
	if err := x.SyncMetadata(ctx, s.ID, []string{m3.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("after SyncMetadata moves m3 to projA", nil)

	// Move m3 back to projB, then test Delete invalidation.
	if _, err := e.st.Exec(ctx, `UPDATE memories SET project_id = ? WHERE id = ?`, e.projB, m3.ID); err != nil {
		t.Fatal(err)
	}
	if err := x.SyncMetadata(ctx, s.ID, []string{m3.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("after SyncMetadata moves m3 back to projB", map[string]any{"exact": true})

	// Cache invalidation on Delete: removing m3 makes projA 100% of space again.
	if err := x.Delete(ctx, []string{m3.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); err != nil {
		t.Fatal(err)
	}
	assertParams("after delete makes projA broad again", nil)
}

// runQdrantSuite exercises the Qdrant backend against a server (the fake,
// or a real Qdrant with -tags qdrant).
func runQdrantSuite(t *testing.T, url, key, prefix string) {
	e := newEnv(t)
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	cfg := config.IndexConfig{
		Backend:              "qdrant",
		QdrantURL:            url,
		QdrantKey:            key,
		QdrantPrefix:         prefix,
		QdrantExactThreshold: config.DefaultQdrantExactThreshold,
	}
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
	// Verify explicit hnsw_ef and auto-raised filtered hnsw_ef against the
	// server (both fake and real Qdrant accept these SearchParams).
	for _, tc := range []struct {
		name  string
		ef    int
		exact int
	}{
		{"explicit-ef", 256, 0},
		{"auto-filtered-ef", 0, 1},
		{"exact-fallback", 0, config.DefaultQdrantExactThreshold},
	} {
		qx, err := index.Open(e.st, config.IndexConfig{
			Backend:              "qdrant",
			QdrantURL:            url,
			QdrantKey:            key,
			QdrantPrefix:         prefix,
			QdrantHNSWEf:         tc.ef,
			QdrantExactThreshold: tc.exact,
		}, log)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		h, err := qx.Search(ctx, s.ID, unit(1, 0.1, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10)
		if err != nil || len(h) != 2 || h[0].MemoryID != m1.ID || h[1].MemoryID != m2.ID {
			t.Fatalf("%s search: hits=%+v err=%v", tc.name, h, err)
		}
	}
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{}, 10); len(hits) != 0 {
		t.Error("empty filter must match nothing")
	}
	both := []string{e.projA, e.projB}

	// Payload filters narrow inside Qdrant; metadata changes (kind, project)
	// reach the payload through SyncMetadata, without re-embedding.
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: both, Kinds: []string{"decision"}}, 10); len(hits) != 0 {
		t.Errorf("kind filter before update: %+v", hits)
	}
	if _, err := e.st.Exec(ctx, `UPDATE memories SET kind = 'decision', project_id = ? WHERE id = ?`, e.projB, m2.ID); err != nil {
		t.Fatal(err)
	}
	if err := x.SyncMetadata(ctx, s.ID, []string{m1.ID, m2.ID, m3.ID, "unknown"}); err != nil {
		t.Fatal(err)
	}
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: both, Kinds: []string{"decision"}}, 10); len(hits) != 1 || hits[0].MemoryID != m2.ID {
		t.Errorf("kind filter after update: %+v", hits)
	}
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projA}}, 10); len(hits) != 1 || hits[0].MemoryID != m1.ID {
		t.Errorf("project filter after move: %+v", hits)
	}
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: both, Modes: []string{"auto"}, Trusts: []string{"agent"}}, 10); len(hits) != 0 {
		t.Errorf("trust filter: %+v", hits)
	}
	if _, err := e.st.Exec(ctx, `UPDATE memories SET kind = 'fact', project_id = ? WHERE id = ?`, e.projA, m2.ID); err != nil {
		t.Fatal(err)
	}
	if err := x.SyncMetadata(ctx, s.ID, []string{m2.ID}); err != nil {
		t.Fatal(err)
	}

	// Collections written by older versions (payload without kind, mode,
	// trust; only the project_id index) are completed on reconcile.
	col := index.CollectionName(prefix, modelA)
	qdrantCall(t, url, key, http.MethodPut, "/collections/"+col+"/points/payload?wait=true", map[string]any{
		"points":  []string{index.PointID(m3.ID)},
		"payload": map[string]any{"memory_id": m3.ID, "project_id": e.projB, "content_hash": m3.ContentHash},
	})
	for _, f := range []string{"kind", "mode", "trust"} {
		qdrantCall(t, url, key, http.MethodDelete, "/collections/"+col+"/index/"+f+"?wait=true", nil)
	}
	x = open()
	if _, err := x.EnsureSpace(ctx, modelA); err != nil {
		t.Fatal(err)
	}
	if hits, _ := x.Search(ctx, s.ID, unit(1, 0, 0), index.Filter{ProjectIDs: []string{e.projB}, Kinds: []string{"fact"}}, 10); len(hits) != 1 || hits[0].MemoryID != m3.ID {
		t.Errorf("payload not backfilled: %+v", hits)
	}
	info, err := x.(*index.Qdrant).Collection(ctx, modelA)
	if err != nil || info == nil || info.Dim != 3 || info.Points != 3 || len(info.MissingPayloadIndexes()) != 0 {
		t.Errorf("collection info = %+v %v", info, err)
	}
	if v, err := x.(*index.Qdrant).Version(ctx); err != nil || v == "" {
		t.Errorf("version = %q %v", v, err)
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

	// Back to the sqlite backend with qdrant_url still set: the vectors are
	// copied back, nothing is re-embedded. While Qdrant is unreachable
	// nothing is dropped.
	if _, err := x.Upsert(ctx, b.ID, []index.Item{{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(0, 1, 0)}}); err != nil {
		t.Fatal(err)
	}
	down, err := index.Open(e.st, config.IndexConfig{Backend: "sqlite", QdrantURL: "http://127.0.0.1:1", QdrantPrefix: prefix}, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := down.EnsureSpace(ctx, modelB); err == nil {
		t.Error("unreachable qdrant: EnsureSpace succeeded")
	}
	if h, _ := down.Hashes(ctx, b.ID, nil); len(h) != 1 {
		t.Errorf("unreachable qdrant dropped rows: %v", h)
	}
	back, err := index.Open(e.st, config.IndexConfig{Backend: "sqlite", QdrantURL: url, QdrantKey: key, QdrantPrefix: prefix}, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := back.EnsureSpace(ctx, modelB); err != nil {
		t.Fatal(err)
	}
	if h, _ := back.Hashes(ctx, b.ID, nil); len(h) != 1 || h[m2.ID] != m2.ContentHash {
		t.Errorf("copied back: %v", h)
	}
	if hits, _ := back.Search(ctx, b.ID, unit(0, 1, 0), index.Filter{ProjectIDs: both}, 10); len(hits) != 1 || hits[0].MemoryID != m2.ID || hits[0].Score < 0.99 {
		t.Errorf("search after copy back: %+v", hits)
	}
	// And forward again: the qdrant backend moves them to Qdrant.
	x = open()
	if _, err := x.EnsureSpace(ctx, modelB); err != nil {
		t.Fatal(err)
	}
	var inSQLite int
	_ = e.st.QueryRow(ctx, `SELECT count(*) FROM memory_embeddings WHERE length(vector) > 0`).Scan(&inSQLite)
	if inSQLite != 0 {
		t.Errorf("%d vectors left in SQLite", inSQLite)
	}

	// Back to the sqlite backend without qdrant_url: rows without vectors
	// are dropped (re-embedded).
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
