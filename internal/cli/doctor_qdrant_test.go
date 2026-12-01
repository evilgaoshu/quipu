package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestDoctorQdrant(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "q.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	model := provider.EmbeddingModel{Provider: "gemini", Model: "gemini-embedding-2", Dim: 768}
	if _, err := index.NewSQLite(st, nil).EnsureSpace(ctx, model); err != nil {
		t.Fatal(err)
	}

	// A minimal Qdrant: the collection's dimension and payload indexes are
	// set per case; nil means the collection does not exist.
	var collection map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("api-key") != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/":
			json.NewEncoder(w).Encode(map[string]any{"title": "qdrant", "version": "9.9.9"})
		case "/collections":
			json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"collections": []any{}}})
		case "/collections/" + index.CollectionName("quipu", model):
			if collection == nil {
				w.WriteHeader(http.StatusNotFound)
				json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"error": "Not found"}})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"result": collection})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	coll := func(dim int, indexes ...string) map[string]any {
		schema := map[string]any{}
		for _, f := range indexes {
			schema[f] = map[string]any{"data_type": "keyword"}
		}
		return map[string]any{"status": "green", "points_count": 0, "payload_schema": schema,
			"config": map[string]any{"params": map[string]any{"vectors": map[string]any{"size": dim, "distance": "Cosine"}}}}
	}
	check := func(cfg config.IndexConfig) (string, *doctor) {
		var buf bytes.Buffer
		d := &doctor{out: &buf}
		checkVectorBackend(ctx, cfg, st, d)
		return buf.String(), d
	}
	cfg := config.IndexConfig{Backend: "qdrant", QdrantURL: srv.URL, QdrantKey: "k", QdrantPrefix: "quipu"}

	collection = coll(768, "kind", "mode", "project_id", "trust")
	out, d := check(cfg)
	if d.fails+d.warns != 0 || !strings.Contains(out, "Qdrant 9.9.9 reachable") || !strings.Contains(out, "0 points, 0 in SQLite bookkeeping") {
		t.Errorf("healthy:\n%s", out)
	}
	collection = coll(768, "project_id")
	if out, d := check(cfg); d.warns != 1 || !strings.Contains(out, "payload indexes missing: kind, mode, trust") {
		t.Errorf("missing indexes:\n%s", out)
	}
	collection = coll(1536, "kind", "mode", "project_id", "trust")
	if out, d := check(cfg); d.fails != 1 || !strings.Contains(out, "has 1536 dimensions") {
		t.Errorf("wrong dimension:\n%s", out)
	}
	collection = nil
	if out, d := check(cfg); d.warns != 1 || !strings.Contains(out, "no collection") {
		t.Errorf("no collection:\n%s", out)
	}
	bad := cfg
	bad.QdrantKey = "wrong"
	if out, d := check(bad); d.fails != 1 || !strings.Contains(out, "keyword search still works") {
		t.Errorf("bad key:\n%s", out)
	}
	// The sqlite backend says nothing when no vector is left in Qdrant.
	if out, _ := check(config.IndexConfig{Backend: "sqlite"}); out != "" {
		t.Errorf("sqlite backend:\n%s", out)
	}
}
