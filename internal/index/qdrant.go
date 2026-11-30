package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Qdrant is the Index backed by a Qdrant server (REST API), selected with
// index.backend = "qdrant".
//
// SQLite stays the source of truth: embedding_spaces holds the spaces and
// their states exactly as with the SQLite backend (so model switches,
// building/active/retired and `quipu reindex` behave the same), and
// memory_embeddings keeps one bookkeeping row per stored vector (project,
// content hash, an empty vector BLOB). Only the vectors live in Qdrant, one
// collection per space named {prefix}__{provider_model slug}__{dim}
// ("quipu__gemini_gemini_embedding_2__768"), cosine distance, payload
// {memory_id, project_id, content_hash} with a keyword index on project_id.
//
// EnsureSpace reconciles a space with its collection: a missing collection
// is created; vectors still stored in SQLite (switching from the sqlite
// backend) are uploaded instead of re-embedded; bookkeeping rows whose point
// is missing in Qdrant (e.g. a wiped Qdrant volume) are dropped so the
// reindex that follows re-embeds exactly those memories.
type Qdrant struct {
	st     *store.Store
	log    *slog.Logger
	base   string
	key    string
	prefix string
	http   *http.Client

	mu sync.Mutex // serialises writes
}

// QdrantOptions configures NewQdrant.
type QdrantOptions struct {
	URL    string
	APIKey string
	// Prefix of collection names (default "quipu").
	Prefix string
	// HTTPClient overrides the client (tests); Timeout applies otherwise.
	HTTPClient *http.Client
	Timeout    time.Duration
}

// NewQdrant returns the Qdrant-backed index. It does not contact Qdrant;
// EnsureSpace (called when the server starts) does.
func NewQdrant(st *store.Store, opts QdrantOptions, log *slog.Logger) (*Qdrant, error) {
	if log == nil {
		log = slog.Default()
	}
	u, err := url.Parse(strings.TrimSpace(opts.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("index: qdrant_url %q: want http(s)://host:port", opts.URL)
	}
	if opts.Prefix == "" {
		opts.Prefix = "quipu"
	}
	if strings.Contains(opts.Prefix, "/") {
		return nil, fmt.Errorf("index: qdrant collection prefix %q must not contain '/'", opts.Prefix)
	}
	c := opts.HTTPClient
	if c == nil {
		t := opts.Timeout
		if t <= 0 {
			t = 30 * time.Second
		}
		c = &http.Client{Timeout: t}
	}
	return &Qdrant{st: st, log: log, base: strings.TrimRight(u.String(), "/"), key: opts.APIKey, prefix: opts.Prefix, http: c}, nil
}

// CollectionName returns the collection of a space's model.
func CollectionName(prefix string, m provider.EmbeddingModel) string {
	return prefix + "__" + slug(m.Provider+"_"+m.Model) + "__" + fmt.Sprint(m.Dim)
}

func slug(s string) string {
	var b strings.Builder
	last := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		default:
			c = '_'
		}
		if c == '_' && last == '_' {
			continue
		}
		b.WriteByte(c)
		last = c
	}
	return strings.Trim(b.String(), "_")
}

// pointID maps a memory id to a Qdrant point id (UUID): a ULID is 128 bits
// and is used as is; other ids are hashed.
func pointID(memoryID string) string {
	var b [16]byte
	if u, err := ulid.ParseStrict(memoryID); err == nil {
		b = u
	} else {
		sum := sha256.Sum256([]byte(memoryID))
		copy(b[:], sum[:16])
	}
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// ---- HTTP ----

type qdrantError struct {
	Status int
	Msg    string
}

func (e *qdrantError) Error() string { return fmt.Sprintf("qdrant: HTTP %d: %s", e.Status, e.Msg) }

func (x *Qdrant) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, x.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if x.key != "" {
		req.Header.Set("api-key", x.key)
	}
	resp, err := x.http.Do(req)
	if err != nil {
		return fmt.Errorf("qdrant: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("qdrant: read response: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Status struct {
				Error string `json:"error"`
			} `json:"status"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &e) == nil && e.Status.Error != "" {
			msg = e.Status.Error
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &qdrantError{Status: resp.StatusCode, Msg: msg}
	}
	if out == nil {
		return nil
	}
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("qdrant: decode response: %w", err)
	}
	return json.Unmarshal(env.Result, out)
}

func isNotFound(err error) bool {
	var qe *qdrantError
	return errors.As(err, &qe) && qe.Status == http.StatusNotFound
}

type qPoint struct {
	ID      string         `json:"id"`
	Vector  []float32      `json:"vector,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

func (x *Qdrant) collectionExists(ctx context.Context, name string) (bool, error) {
	err := x.do(ctx, http.MethodGet, "/collections/"+url.PathEscape(name), nil, &json.RawMessage{})
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (x *Qdrant) createCollection(ctx context.Context, name string, dim int) error {
	if err := x.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name),
		map[string]any{"vectors": map[string]any{"size": dim, "distance": "Cosine"}}, nil); err != nil {
		return err
	}
	return x.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name)+"/index?wait=true",
		map[string]any{"field_name": "project_id", "field_schema": "keyword"}, nil)
}

func (x *Qdrant) upsertPoints(ctx context.Context, name string, pts []qPoint) error {
	for start := 0; start < len(pts); start += 256 {
		chunk := pts[start:min(start+256, len(pts))]
		if err := x.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name)+"/points?wait=true",
			map[string]any{"points": chunk}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (x *Qdrant) deletePoints(ctx context.Context, name string, memoryIDs []string) error {
	for start := 0; start < len(memoryIDs); start += 500 {
		chunk := memoryIDs[start:min(start+500, len(memoryIDs))]
		ids := make([]string, len(chunk))
		for i, id := range chunk {
			ids[i] = pointID(id)
		}
		err := x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(name)+"/points/delete?wait=true",
			map[string]any{"points": ids}, nil)
		if err != nil && !isNotFound(err) {
			return err
		}
	}
	return nil
}

// scrollIDs returns memory id -> content hash of every point.
func (x *Qdrant) scrollIDs(ctx context.Context, name string) (map[string]string, error) {
	out := map[string]string{}
	var offset any
	for {
		req := map[string]any{"limit": 1000, "with_payload": []string{"memory_id", "content_hash"}, "with_vector": false}
		if offset != nil {
			req["offset"] = offset
		}
		var res struct {
			Points []struct {
				Payload struct {
					MemoryID    string `json:"memory_id"`
					ContentHash string `json:"content_hash"`
				} `json:"payload"`
			} `json:"points"`
			Next any `json:"next_page_offset"`
		}
		if err := x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(name)+"/points/scroll", req, &res); err != nil {
			return nil, err
		}
		for _, p := range res.Points {
			out[p.Payload.MemoryID] = p.Payload.ContentHash
		}
		if res.Next == nil || len(res.Points) == 0 {
			return out, nil
		}
		offset = res.Next
	}
}

// ---- Index ----

func (x *Qdrant) sqlite() *SQLite {
	return &SQLite{st: x.st, log: x.log, loaded: map[int64]*memSpace{}}
}

// Spaces implements Index.
func (x *Qdrant) Spaces(ctx context.Context) ([]Space, error) { return x.sqlite().Spaces(ctx) }

// Active implements Index.
func (x *Qdrant) Active(ctx context.Context) (*Space, error) { return x.sqlite().Active(ctx) }

// Lookup implements Index.
func (x *Qdrant) Lookup(ctx context.Context, m provider.EmbeddingModel) (*Space, error) {
	return x.sqlite().Lookup(ctx, m)
}

// Activate implements Index.
func (x *Qdrant) Activate(ctx context.Context, spaceID int64) error {
	return x.sqlite().Activate(ctx, spaceID)
}

// Retire implements Index.
func (x *Qdrant) Retire(ctx context.Context, spaceID int64) error {
	return x.sqlite().Retire(ctx, spaceID)
}

// Hashes implements Index (bookkeeping rows).
func (x *Qdrant) Hashes(ctx context.Context, spaceID int64, memoryIDs []string) (map[string]string, error) {
	return x.sqlite().Hashes(ctx, spaceID, memoryIDs)
}

// EnsureSpace implements Index and reconciles the space's collection.
func (x *Qdrant) EnsureSpace(ctx context.Context, m provider.EmbeddingModel) (*Space, error) {
	s, err := x.sqlite().EnsureSpace(ctx, m)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if err := x.reconcile(ctx, s); err != nil {
		return nil, err
	}
	return s, nil
}

func (x *Qdrant) reconcile(ctx context.Context, s *Space) error {
	name := CollectionName(x.prefix, s.Model)
	exists, err := x.collectionExists(ctx, name)
	if err != nil {
		return fmt.Errorf("index: qdrant collection %s: %w", name, err)
	}
	if !exists {
		if err := x.createCollection(ctx, name, s.Model.Dim); err != nil {
			return fmt.Errorf("index: create qdrant collection %s: %w", name, err)
		}
		x.log.Info("index: created qdrant collection", "collection", name)
	}
	// Vectors still in SQLite (previous sqlite backend): upload them.
	moved, err := x.uploadSQLiteVectors(ctx, s, name)
	if err != nil {
		return err
	}
	if moved > 0 {
		x.log.Info("index: moved vectors from SQLite to qdrant", "collection", name, "vectors", moved)
	}
	// Bookkeeping rows without a point are dropped so reindex refills them.
	have, err := x.scrollIDs(ctx, name)
	if err != nil {
		return fmt.Errorf("index: list qdrant points: %w", err)
	}
	book, err := x.sqlite().Hashes(ctx, s.ID, nil)
	if err != nil {
		return err
	}
	var missing []string
	for id, h := range book {
		if have[id] != h {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		x.log.Warn("index: vectors missing in qdrant; they will be re-embedded", "collection", name, "count", len(missing))
		if err := x.deleteRows(ctx, s.ID, missing); err != nil {
			return err
		}
	}
	return nil
}

func (x *Qdrant) uploadSQLiteVectors(ctx context.Context, s *Space, name string) (int, error) {
	total := 0
	for {
		rows, err := x.st.Query(ctx, `SELECT memory_id, project_id, content_hash, vector FROM memory_embeddings
			WHERE space_id = ? AND length(vector) > 0 LIMIT 512`, s.ID)
		if err != nil {
			return total, err
		}
		var pts []qPoint
		var ids []string
		for rows.Next() {
			var id, project, hash string
			var blob []byte
			if err := rows.Scan(&id, &project, &hash, &blob); err != nil {
				rows.Close()
				return total, err
			}
			ids = append(ids, id)
			if v, ok := decode(blob, s.Model.Dim); ok {
				pts = append(pts, qPoint{ID: pointID(id), Vector: v,
					Payload: map[string]any{"memory_id": id, "project_id": project, "content_hash": hash}})
			}
		}
		if err := rows.Close(); err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		if err := x.upsertPoints(ctx, name, pts); err != nil {
			return total, fmt.Errorf("index: upload vectors to qdrant: %w", err)
		}
		args := []any{s.ID}
		for _, id := range ids {
			args = append(args, id)
		}
		if _, err := x.st.Exec(ctx, `UPDATE memory_embeddings SET vector = X'' WHERE space_id = ? AND memory_id IN (`+
			placeholders(len(ids))+`)`, args...); err != nil {
			return total, err
		}
		total += len(pts)
	}
}

func (x *Qdrant) deleteRows(ctx context.Context, spaceID int64, ids []string) error {
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := []any{spaceID}
		for _, id := range chunk {
			args = append(args, id)
		}
		if _, err := x.st.Exec(ctx, `DELETE FROM memory_embeddings WHERE space_id = ? AND memory_id IN (`+
			placeholders(len(chunk))+`)`, args...); err != nil {
			return fmt.Errorf("index: delete bookkeeping rows: %w", err)
		}
	}
	return nil
}

func (x *Qdrant) space(ctx context.Context, spaceID int64) (*Space, error) {
	s, err := x.sqlite().getSpace(ctx, x.st.Q, `id = ?`, spaceID)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("index: space %d not found", spaceID)
	}
	return s, nil
}

// Upsert implements Index: vectors go to Qdrant, bookkeeping rows to
// SQLite, only for memories that are still active with the same content.
func (x *Qdrant) Upsert(ctx context.Context, spaceID int64, items []Item) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	s, err := x.space(ctx, spaceID)
	if err != nil {
		return 0, err
	}
	for _, it := range items {
		if len(it.Vector) != s.Model.Dim {
			return 0, fmt.Errorf("index: vector for %s has %d dimensions, space %d has %d", it.MemoryID, len(it.Vector), spaceID, s.Model.Dim)
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	// Which items still qualify (outside a write transaction: the HTTP call
	// must not hold the SQLite writer).
	byID := map[string]Item{}
	args := []any{}
	for _, it := range items {
		byID[it.MemoryID] = it
		args = append(args, it.MemoryID)
	}
	rows, err := x.st.Query(ctx, `SELECT id, project_id, content_hash FROM memories WHERE status = 'active' AND id IN (`+
		placeholders(len(args))+`)`, args...)
	if err != nil {
		return 0, err
	}
	project := map[string]string{}
	var pts []qPoint
	for rows.Next() {
		var id, pid, hash string
		if err := rows.Scan(&id, &pid, &hash); err != nil {
			rows.Close()
			return 0, err
		}
		it := byID[id]
		if hash != it.ContentHash {
			continue
		}
		project[id] = pid
		pts = append(pts, qPoint{ID: pointID(id), Vector: it.Vector,
			Payload: map[string]any{"memory_id": id, "project_id": pid, "content_hash": hash}})
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(pts) == 0 {
		return 0, nil
	}
	name := CollectionName(x.prefix, s.Model)
	if err := x.upsertPoints(ctx, name, pts); err != nil {
		return 0, fmt.Errorf("index: qdrant upsert: %w", err)
	}
	written := 0
	var undo []string
	err = x.st.InTx(ctx, func(q *store.Q) error {
		written, undo = 0, nil
		now := store.FormatTime(domain.Now())
		for id := range project {
			it := byID[id]
			var pid string
			err := q.QueryRow(ctx, `INSERT INTO memory_embeddings (space_id, memory_id, project_id, content_hash, vector, created_at)
				SELECT ?, m.id, m.project_id, m.content_hash, X'', ? FROM memories m
				WHERE m.id = ? AND m.status = 'active' AND m.content_hash = ?
				ON CONFLICT(space_id, memory_id) DO UPDATE SET project_id = excluded.project_id,
					content_hash = excluded.content_hash, vector = X'', created_at = excluded.created_at
				RETURNING project_id`, spaceID, now, id, it.ContentHash).Scan(&pid)
			if errors.Is(err, sql.ErrNoRows) {
				undo = append(undo, id) // changed meanwhile
				continue
			}
			if err != nil {
				return fmt.Errorf("index: upsert %s: %w", id, err)
			}
			written++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if len(undo) > 0 {
		if err := x.deletePoints(ctx, name, undo); err != nil {
			x.log.Warn("index: qdrant cleanup", "err", err)
		}
	}
	return written, nil
}

// Delete implements Index.
func (x *Qdrant) Delete(ctx context.Context, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	spaces, err := x.Spaces(ctx)
	if err != nil {
		return err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, s := range spaces {
		if err := x.deletePoints(ctx, CollectionName(x.prefix, s.Model), memoryIDs); err != nil {
			return fmt.Errorf("index: qdrant delete: %w", err)
		}
	}
	for start := 0; start < len(memoryIDs); start += 500 {
		chunk := memoryIDs[start:min(start+500, len(memoryIDs))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if _, err := x.st.Exec(ctx, `DELETE FROM memory_embeddings WHERE memory_id IN (`+placeholders(len(chunk))+`)`, args...); err != nil {
			return fmt.Errorf("index: delete: %w", err)
		}
	}
	return nil
}

// Prune implements Index: retired spaces lose their collections too.
func (x *Qdrant) Prune(ctx context.Context) (int, int, error) {
	spaces, err := x.Spaces(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, s := range spaces {
		if s.Status != SpaceRetired {
			continue
		}
		name := CollectionName(x.prefix, s.Model)
		if err := x.do(ctx, http.MethodDelete, "/collections/"+url.PathEscape(name), nil, nil); err != nil && !isNotFound(err) {
			return 0, 0, fmt.Errorf("index: delete qdrant collection %s: %w", name, err)
		}
	}
	return x.sqlite().Prune(ctx)
}

// Search implements Index.
func (x *Qdrant) Search(ctx context.Context, spaceID int64, vec []float32, f Filter, k int) ([]Hit, error) {
	if k <= 0 || len(f.ProjectIDs) == 0 || len(vec) == 0 {
		return nil, nil
	}
	s, err := x.space(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	if len(vec) != s.Model.Dim {
		return nil, fmt.Errorf("index: query has %d dimensions, space %d has %d", len(vec), spaceID, s.Model.Dim)
	}
	var res []struct {
		Score   float32 `json:"score"`
		Payload struct {
			MemoryID string `json:"memory_id"`
		} `json:"payload"`
	}
	err = x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(CollectionName(x.prefix, s.Model))+"/points/search", map[string]any{
		"vector":       vec,
		"limit":        k,
		"with_payload": []string{"memory_id"},
		"filter":       map[string]any{"must": []any{map[string]any{"key": "project_id", "match": map[string]any{"any": f.ProjectIDs}}}},
	}, &res)
	if err != nil {
		return nil, fmt.Errorf("index: qdrant search: %w", err)
	}
	out := make([]Hit, 0, len(res))
	for _, r := range res {
		if r.Payload.MemoryID != "" {
			out = append(out, Hit{MemoryID: r.Payload.MemoryID, Score: r.Score})
		}
	}
	return out, nil
}

var _ Index = (*Qdrant)(nil)
