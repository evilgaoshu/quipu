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
	dim           int
	sparseVectors map[string]json.RawMessage
	points        map[string]fakePoint
	indexes       map[string]bool
}

type fakeSparse struct {
	Indices []uint32  `json:"indices"`
	Values  []float32 `json:"values"`
}

type fakePoint struct {
	vec     []float32
	sparse  map[string]fakeSparse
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
		params := map[string]any{"vectors": map[string]any{"size": col.dim, "distance": "Cosine"}}
		if len(col.sparseVectors) > 0 {
			params["sparse_vectors"] = col.sparseVectors
		}
		f.reply(w, 200, map[string]any{"status": "green", "points_count": len(col.points), "indexed_vectors_count": 0,
			"payload_schema": schema, "config": map[string]any{"params": params}})
	case rest == "" && r.Method == http.MethodPut:
		var v struct {
			Size int `json:"size"`
		}
		json.Unmarshal(body["vectors"], &v)
		var sv map[string]json.RawMessage
		if raw, ok := body["sparse_vectors"]; ok {
			json.Unmarshal(raw, &sv)
		}
		f.cols[name] = &fakeCollection{dim: v.Size, sparseVectors: sv, points: map[string]fakePoint{}, indexes: map[string]bool{}}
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
			ID      string          `json:"id"`
			Vector  json.RawMessage `json:"vector"`
			Payload map[string]any  `json:"payload"`
		}
		json.Unmarshal(body["points"], &pts)
		for _, p := range pts {
			var dense []float32
			sp := map[string]fakeSparse{}
			if json.Unmarshal(p.Vector, &dense) != nil {
				var named map[string]json.RawMessage
				if err := json.Unmarshal(p.Vector, &named); err != nil {
					f.reply(w, 400, "bad vector")
					return
				}
				if raw, ok := named[""]; ok {
					json.Unmarshal(raw, &dense)
				}
				for k, raw := range named {
					if k == "" {
						continue
					}
					if _, exists := col.sparseVectors[k]; !exists {
						f.reply(w, 400, "Not existing vector name error: "+k)
						return
					}
					var sv fakeSparse
					if err := json.Unmarshal(raw, &sv); err != nil {
						f.reply(w, 400, "bad sparse vector")
						return
					}
					sp[k] = sv
				}
			}
			if len(dense) != col.dim {
				f.reply(w, 400, "wrong vector dimension")
				return
			}
			col.points[p.ID] = fakePoint{vec: provider.Normalize(append([]float32(nil), dense...)), sparse: sp, payload: p.Payload}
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
		var withBool bool
		var withNames []string
		wantVec := (json.Unmarshal(body["with_vector"], &withBool) == nil && withBool) ||
			(json.Unmarshal(body["with_vector"], &withNames) == nil && len(withNames) > 0)
		for _, id := range ids {
			pt := map[string]any{"id": id, "payload": col.points[id].payload}
			if wantVec {
				pt["vector"] = col.points[id].vec
			}
			out = append(out, pt)
		}
		f.reply(w, 200, map[string]any{"points": out, "next_page_offset": nil})
	case rest == "points/query/batch" && r.Method == http.MethodPost:
		var searches []struct {
			Using  string          `json:"using"`
			Query  json.RawMessage `json:"query"`
			Limit  int             `json:"limit"`
			Filter struct {
				Must []struct {
					Key   string `json:"key"`
					Match struct {
						Any []string `json:"any"`
					} `json:"match"`
				} `json:"must"`
			} `json:"filter"`
		}
		json.Unmarshal(body["searches"], &searches)
		results := make([]map[string]any, 0, len(searches))
		for _, s := range searches {
			matches := func(p fakePoint) bool {
				for _, m := range s.Filter.Must {
					if !slices.Contains(m.Match.Any, fmt.Sprint(p.payload[m.Key])) {
						return false
					}
				}
				return true
			}
			type hit struct {
				id    string
				score float64
			}
			var hits []hit
			if s.Using == "" {
				var vec []float32
				json.Unmarshal(s.Query, &vec)
				q := provider.Normalize(append([]float32(nil), vec...))
				for id, p := range col.points {
					if !matches(p) {
						continue
					}
					var d float64
					for i := range q {
						d += float64(q[i] * p.vec[i])
					}
					hits = append(hits, hit{id, d})
				}
			} else {
				if _, exists := col.sparseVectors[s.Using]; !exists {
					f.reply(w, 400, "Not existing vector name error: "+s.Using)
					return
				}
				var qsv fakeSparse
				json.Unmarshal(s.Query, &qsv)
				// Compute collection-level df for IDF modifier.
				df := map[uint32]int{}
				nDocs := float64(len(col.points))
				for _, p := range col.points {
					for _, idx := range p.sparse[s.Using].Indices {
						df[idx]++
					}
				}
				qWeights := make(map[uint32]float64, len(qsv.Indices))
				for i, idx := range qsv.Indices {
					d := float64(df[idx])
					idf := math.Log((nDocs-d+0.5)/(d+0.5) + 1.0)
					qWeights[idx] = float64(qsv.Values[i]) * idf
				}
				for id, p := range col.points {
					if !matches(p) {
						continue
					}
					psv := p.sparse[s.Using]
					var score float64
					for i, idx := range psv.Indices {
						if qw, ok := qWeights[idx]; ok {
							score += float64(psv.Values[i]) * qw
						}
					}
					if score > 0 {
						hits = append(hits, hit{id, score})
					}
				}
			}
			sort.Slice(hits, func(i, j int) bool {
				if hits[i].score != hits[j].score {
					return hits[i].score > hits[j].score
				}
				return hits[i].id < hits[j].id
			})
			if len(hits) > s.Limit {
				hits = hits[:s.Limit]
			}
			pts := make([]map[string]any, 0, len(hits))
			for _, h := range hits {
				pts = append(pts, map[string]any{
					"id":      h.id,
					"score":   h.score,
					"payload": map[string]any{"memory_id": col.points[h.id].payload["memory_id"]},
				})
			}
			results = append(results, map[string]any{"points": pts})
		}
		f.reply(w, 200, results)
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
	m1 := e.insert(t, "a", "one busy_timeout pragma")
	m2 := e.insert(t, "a", "two 提交信息规范")
	m3 := e.insert(t, "b", "three ERR_QUOTA_4291")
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

	// Sparse vectors + HybridSearcher: new collections have sparse_vectors
	// ("bm25", modifier: idf) populated by both SQLite migration (m1) and
	// Upsert (m2, m3).
	hs, ok := x.(index.HybridSearcher)
	if !ok {
		t.Fatal("Qdrant does not implement HybridSearcher")
	}
	if !hs.HasSparse(ctx, s.ID) {
		t.Fatal("HasSparse = false on new collection")
	}
	dhits, shits, used, err := hs.SearchHybrid(ctx, s.ID, unit(1, 0.1, 0), "提交信息", index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil || !used || len(dhits) != 2 || dhits[0].MemoryID != m1.ID || len(shits) != 1 || shits[0].MemoryID != m2.ID || shits[0].Score <= 0 {
		t.Fatalf("SearchHybrid CJK: used=%v dense=%+v sparse=%+v err=%v", used, dhits, shits, err)
	}
	// m1 was migrated from SQLite without re-embedding and still got its sparse vector.
	_, shits, used, err = hs.SearchHybrid(ctx, s.ID, unit(0, 1, 0), "busy_timeout", index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil || !used || len(shits) != 1 || shits[0].MemoryID != m1.ID || shits[0].Score <= 0 {
		t.Fatalf("SearchHybrid migrated m1: used=%v sparse=%+v err=%v", used, shits, err)
	}
	// Punctuation-only query skips sparse leg while reporting usedSparse=true.
	dhits, shits, used, err = hs.SearchHybrid(ctx, s.ID, unit(1, 0, 0), "--- !!!", index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil || !used || len(dhits) != 2 || len(shits) != 0 {
		t.Fatalf("SearchHybrid punctuation: used=%v dense=%+v sparse=%+v err=%v", used, dhits, shits, err)
	}
	// Content update + re-Upsert refreshes the sparse vector.
	if _, err := e.st.Exec(ctx, `UPDATE memories SET content = ?, content_hash = ? WHERE id = ?`, "two fresh_token_xyz 提交信息规范", "hash-v2", m2.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := x.Upsert(ctx, s.ID, []index.Item{{MemoryID: m2.ID, ContentHash: "hash-v2", Vector: unit(1, 1, 0)}}); err != nil || n != 1 {
		t.Fatalf("re-upsert updated content: n=%d err=%v", n, err)
	}
	_, shits, used, err = hs.SearchHybrid(ctx, s.ID, unit(1, 0, 0), "fresh_token_xyz", index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil || !used || len(shits) != 1 || shits[0].MemoryID != m2.ID {
		t.Fatalf("SearchHybrid after content update: used=%v sparse=%+v err=%v", used, shits, err)
	}
	// Restore original m2 content & hash so downstream assertions match m2.ContentHash.
	if _, err := e.st.Exec(ctx, `UPDATE memories SET content = ?, content_hash = ? WHERE id = ?`, m2.Content, m2.ContentHash, m2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Upsert(ctx, s.ID, []index.Item{{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(1, 1, 0)}}); err != nil {
		t.Fatal(err)
	}
	_, shits, _, err = hs.SearchHybrid(ctx, s.ID, unit(1, 0, 0), "fresh_token_xyz", index.Filter{ProjectIDs: []string{e.projA}}, 10)
	if err != nil || len(shits) != 0 {
		t.Fatalf("stale sparse token still matched after restore: %+v %v", shits, err)
	}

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
	// Payload filter narrows both dense and sparse legs in SearchHybrid.
	if dh, sh, used, err := hs.SearchHybrid(ctx, s.ID, unit(1, 0, 0), "busy_timeout 提交信息", index.Filter{ProjectIDs: both, Kinds: []string{"decision"}}, 10); err != nil || !used || len(dh) != 1 || dh[0].MemoryID != m2.ID || len(sh) != 1 || sh[0].MemoryID != m2.ID {
		t.Errorf("SearchHybrid kind filter: used=%v dense=%+v sparse=%+v err=%v", used, dh, sh, err)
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
	if err != nil || info == nil || info.Dim != 3 || info.Points != 3 || !info.SparseVectors || len(info.MissingPayloadIndexes()) != 0 {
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

	// Legacy v1.0 dense-only Qdrant collection (no sparse_vectors):
	// reconcile detects SparseVectors=false, Upsert writes unnamed dense
	// vectors without error, and SearchHybrid returns usedSparse=false so
	// callers fall back to SQLite FTS5.
	legacyCol := index.CollectionName(prefix, modelB)
	qdrantCall(t, url, key, http.MethodDelete, "/collections/"+legacyCol, nil)
	qdrantCall(t, url, key, http.MethodPut, "/collections/"+legacyCol, map[string]any{
		"vectors": map[string]any{"size": 3, "distance": "Cosine"},
	})
	x = open()
	if _, err := x.EnsureSpace(ctx, modelB); err != nil {
		t.Fatalf("legacy v1.0 EnsureSpace: %v", err)
	}
	legacyInfo, err := x.(*index.Qdrant).Collection(ctx, modelB)
	if err != nil || legacyInfo == nil || legacyInfo.SparseVectors {
		t.Fatalf("legacy collection info = %+v %v", legacyInfo, err)
	}
	legacyHS := x.(index.HybridSearcher)
	if legacyHS.HasSparse(ctx, b.ID) {
		t.Error("legacy v1.0 collection reported HasSparse=true")
	}
	if n, err := x.Upsert(ctx, b.ID, []index.Item{{MemoryID: m2.ID, ContentHash: m2.ContentHash, Vector: unit(0, 1, 0)}}); err != nil || n != 1 {
		t.Fatalf("legacy v1.0 Upsert: n=%d err=%v", n, err)
	}
	dh, sh, used, err := legacyHS.SearchHybrid(ctx, b.ID, unit(0, 1, 0), "提交信息", index.Filter{ProjectIDs: both}, 10)
	if err != nil || used || len(sh) != 0 || len(dh) != 1 || dh[0].MemoryID != m2.ID {
		t.Fatalf("legacy v1.0 SearchHybrid: used=%v dense=%+v sparse=%+v err=%v", used, dh, sh, err)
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
