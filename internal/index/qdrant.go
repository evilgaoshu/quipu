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
	"slices"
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
// ("quipu__gemini_gemini_embedding_2__768"), unnamed cosine dense vector plus
// a named "bm25" sparse vector (modifier: "idf", Qdrant >= 1.10) on newly
// created collections, and payload
// {memory_id, project_id, content_hash, kind, mode, trust} with keyword
// indexes on the fields searches filter on (payloadIndexes).
//
// Backward compatibility with v1.0 dense-only collections: Qdrant does not
// allow adding sparse_vectors to an existing collection in place. Reconcile
// detects whether the collection has the "bm25" sparse vector slot; legacy
// dense-only collections keep writing unnamed dense vectors and SearchHybrid
// reports usedSparse=false so internal/search transparently falls back to
// SQLite FTS5. Operators who want sparse search on an existing v1.0 collection
// can opt in by recreating the collection (for example: switch to sqlite +
// reindex to copy dense vectors back without re-embedding, delete the Qdrant
// collection, switch back to qdrant + reindex, or change
// index.qdrant_collection_prefix).
//
// Searches filter by project (and kind, mode, trust when asked) inside
// Qdrant, so that the k candidates are all usable; the payload is a copy
// kept in sync by index jobs (SyncMetadata) and is never trusted: the search
// engine re-checks every hit against SQLite (status, project, permissions).
//
// EnsureSpace reconciles a space with its collection: a missing collection
// is created and missing payload indexes are added; vectors still stored in
// SQLite (switching from the sqlite backend) are uploaded instead of
// re-embedded; bookkeeping rows whose point is missing in Qdrant (e.g. a
// wiped Qdrant volume) are dropped so the reindex that follows re-embeds
// exactly those memories; points whose payload is out of date (written by an
// older version, or a missed update) are corrected.
type Qdrant struct {
	st             *store.Store
	log            *slog.Logger
	base           string
	key            string
	prefix         string
	hnswEf         int
	exactThreshold int
	http           *http.Client

	mu sync.Mutex // serialises writes
	// ready holds the collections reconciled by this process: their payload
	// is complete, so searches may filter on kind, mode and trust there.
	ready sync.Map
	// sparse maps collection name -> bool (whether sparse_vectors.bm25 exists).
	sparse sync.Map

	// counts caches per-project vector counts per space (from SQLite
	// bookkeeping rows) so Search can pick selectivity-aware Qdrant params
	// without querying SQLite on every call. Never holds mu.
	countsMu sync.RWMutex
	counts   map[int64]*spaceCounts
}

type spaceCounts struct {
	total     int
	byProject map[string]int
	at        time.Time
}

const (
	// defaultFilteredHNSWEf is the minimum params.hnsw_ef sent automatically
	// when HNSWEf is 0 (auto) and a search is narrowed by filters but exceeds
	// ExactThreshold.
	defaultFilteredHNSWEf = 512

	// spaceCountsTTL bounds how long cached per-project counts are reused
	// before refreshing from SQLite (external processes may write).
	spaceCountsTTL = 30 * time.Second
)

// payloadIndexes are the payload fields with a keyword index: the fields
// that searches filter on.
var payloadIndexes = []string{"project_id", "kind", "mode", "trust"}

// pointMeta is the memory metadata stored in a point's payload.
type pointMeta struct {
	MemoryID    string `json:"memory_id"`
	ProjectID   string `json:"project_id"`
	ContentHash string `json:"content_hash"`
	Kind        string `json:"kind"`
	Mode        string `json:"mode"`
	Trust       string `json:"trust"`
}

func (m pointMeta) payload() map[string]any {
	return map[string]any{"memory_id": m.MemoryID, "project_id": m.ProjectID, "content_hash": m.ContentHash,
		"kind": m.Kind, "mode": m.Mode, "trust": m.Trust}
}

// QdrantOptions configures NewQdrant.
type QdrantOptions struct {
	URL    string
	APIKey string
	// Prefix of collection names (default "quipu").
	Prefix string
	// HNSWEf sets params.hnsw_ef on HNSW searches. 0 (default) leaves
	// broad searches at Qdrant's default and automatically raises hnsw_ef
	// on narrowed filtered HNSW searches.
	HNSWEf int
	// ExactThreshold enables params.exact = true on narrowed filtered
	// searches when the filtered projects hold at most this many vectors.
	// 0 disables exact fallback.
	ExactThreshold int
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
	if opts.HNSWEf < 0 {
		return nil, fmt.Errorf("index: qdrant_hnsw_ef %d must be >= 0", opts.HNSWEf)
	}
	if opts.ExactThreshold < 0 {
		return nil, fmt.Errorf("index: qdrant_exact_threshold %d must be >= 0", opts.ExactThreshold)
	}
	c := opts.HTTPClient
	if c == nil {
		t := opts.Timeout
		if t <= 0 {
			t = 30 * time.Second
		}
		c = &http.Client{Timeout: t}
	}
	return &Qdrant{
		st:             st,
		log:            log,
		base:           strings.TrimRight(u.String(), "/"),
		key:            opts.APIKey,
		prefix:         opts.Prefix,
		hnswEf:         opts.HNSWEf,
		exactThreshold: opts.ExactThreshold,
		http:           c,
		counts:         map[int64]*spaceCounts{},
	}, nil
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
	Vector  any            `json:"vector,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

func pointVector(dense []float32, content string, hasSparse bool) any {
	if !hasSparse {
		return dense
	}
	sv := buildDocSparse(content)
	if sv.empty() {
		return map[string]any{"": dense}
	}
	return map[string]any{"": dense, sparseVectorName: sv}
}

func (x *Qdrant) collectionExists(ctx context.Context, name string) (bool, error) {
	err := x.do(ctx, http.MethodGet, "/collections/"+url.PathEscape(name), nil, &json.RawMessage{})
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (x *Qdrant) createCollection(ctx context.Context, name string, dim int) error {
	return x.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name),
		map[string]any{
			"vectors":        map[string]any{"size": dim, "distance": "Cosine"},
			"sparse_vectors": map[string]any{sparseVectorName: map[string]any{"modifier": "idf"}},
		}, nil)
}

// ensurePayloadIndexes creates the missing keyword indexes.
func (x *Qdrant) ensurePayloadIndexes(ctx context.Context, name string, have []string) error {
	for _, f := range payloadIndexes {
		if slices.Contains(have, f) {
			continue
		}
		if err := x.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name)+"/index?wait=true",
			map[string]any{"field_name": f, "field_schema": "keyword"}, nil); err != nil {
			return fmt.Errorf("index: qdrant payload index %s.%s: %w", name, f, err)
		}
	}
	return nil
}

// CollectionInfo describes a Qdrant collection (quipu doctor).
type CollectionInfo struct {
	Name string `json:"name"`
	// Status is Qdrant's: green, yellow (optimizing), grey or red.
	Status string `json:"status"`
	Dim    int    `json:"dim"`
	Points int    `json:"points"`
	// Indexed is the number of vectors in the HNSW index; small segments
	// are searched exhaustively and do not count.
	Indexed int `json:"indexed"`
	// PayloadIndexes are the indexed payload fields.
	PayloadIndexes []string `json:"payload_indexes"`
	// SparseVectors reports whether the collection has the "bm25" sparse
	// vector slot for Qdrant-side keyword search (false on v1.0 dense-only
	// collections, which fall back to SQLite FTS5).
	SparseVectors bool `json:"sparse_vectors,omitempty"`
}

// MissingPayloadIndexes returns the payload indexes Quipu expects and the
// collection lacks.
func (c *CollectionInfo) MissingPayloadIndexes() []string {
	var out []string
	for _, f := range payloadIndexes {
		if !slices.Contains(c.PayloadIndexes, f) {
			out = append(out, f)
		}
	}
	return out
}

func (x *Qdrant) collectionInfo(ctx context.Context, name string) (*CollectionInfo, error) {
	var res struct {
		Status        string                     `json:"status"`
		PointsCount   *int                       `json:"points_count"`
		IndexedVecs   *int                       `json:"indexed_vectors_count"`
		PayloadSchema map[string]json.RawMessage `json:"payload_schema"`
		Config        struct {
			Params struct {
				Vectors       json.RawMessage            `json:"vectors"`
				SparseVectors map[string]json.RawMessage `json:"sparse_vectors"`
			} `json:"params"`
		} `json:"config"`
	}
	err := x.do(ctx, http.MethodGet, "/collections/"+url.PathEscape(name), nil, &res)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info := &CollectionInfo{Name: name, Status: res.Status}
	if res.PointsCount != nil {
		info.Points = *res.PointsCount
	}
	if res.IndexedVecs != nil {
		info.Indexed = *res.IndexedVecs
	}
	var v struct {
		Size int `json:"size"`
	}
	if json.Unmarshal(res.Config.Params.Vectors, &v) == nil {
		info.Dim = v.Size
	}
	if _, ok := res.Config.Params.SparseVectors[sparseVectorName]; ok {
		info.SparseVectors = true
	}
	for f := range res.PayloadSchema {
		info.PayloadIndexes = append(info.PayloadIndexes, f)
	}
	slices.Sort(info.PayloadIndexes)
	return info, nil
}

func (x *Qdrant) collectionHasSparse(ctx context.Context, name string) bool {
	if v, ok := x.sparse.Load(name); ok {
		return v.(bool)
	}
	info, err := x.collectionInfo(ctx, name)
	if err != nil || info == nil {
		return false
	}
	x.sparse.Store(name, info.SparseVectors)
	return info.SparseVectors
}

// Collection returns the collection of a model's space, or nil when it
// does not exist.
func (x *Qdrant) Collection(ctx context.Context, m provider.EmbeddingModel) (*CollectionInfo, error) {
	return x.collectionInfo(ctx, CollectionName(x.prefix, m))
}

// Version checks that the server answers with the configured API key and
// returns its version.
func (x *Qdrant) Version(ctx context.Context) (string, error) {
	var root struct {
		Version string `json:"version"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, x.base+"/", nil)
	if err != nil {
		return "", err
	}
	if x.key != "" {
		req.Header.Set("api-key", x.key)
	}
	resp, err := x.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("qdrant: %w", err)
	}
	if resp.StatusCode/100 == 2 {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&root)
	}
	resp.Body.Close()
	// The root may be public: an authenticated call proves the key.
	if err := x.do(ctx, http.MethodGet, "/collections", nil, &json.RawMessage{}); err != nil {
		return root.Version, err
	}
	return root.Version, nil
}

// URL returns the server URL.
func (x *Qdrant) URL() string { return x.base }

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

// scrollMeta returns the payload of every point by memory id.
func (x *Qdrant) scrollMeta(ctx context.Context, name string) (map[string]pointMeta, error) {
	out := map[string]pointMeta{}
	var offset any
	for {
		req := map[string]any{"limit": 1000, "with_payload": []string{"memory_id", "project_id", "content_hash", "kind", "mode", "trust"}, "with_vector": false}
		if offset != nil {
			req["offset"] = offset
		}
		var res struct {
			Points []struct {
				Payload pointMeta `json:"payload"`
			} `json:"points"`
			Next any `json:"next_page_offset"`
		}
		if err := x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(name)+"/points/scroll", req, &res); err != nil {
			return nil, err
		}
		for _, p := range res.Points {
			out[p.Payload.MemoryID] = p.Payload
		}
		if res.Next == nil || len(res.Points) == 0 {
			return out, nil
		}
		offset = res.Next
	}
}

// qVector is a point read back with its vector.
type qVector struct {
	MemoryID    string
	ContentHash string
	Vector      []float32
}

// scrollVectors calls fn with every point's dense vector, in pages.
func (x *Qdrant) scrollVectors(ctx context.Context, name string, fn func([]qVector) error) error {
	var offset any
	for {
		// Request only the unnamed default dense vector ("") so sparse
		// vectors are not transferred during Qdrant -> SQLite migration.
		req := map[string]any{"limit": 256, "with_payload": []string{"memory_id", "content_hash"}, "with_vector": []string{""}}
		if offset != nil {
			req["offset"] = offset
		}
		var res struct {
			Points []struct {
				Payload pointMeta       `json:"payload"`
				Vector  json.RawMessage `json:"vector"`
			} `json:"points"`
			Next any `json:"next_page_offset"`
		}
		if err := x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(name)+"/points/scroll", req, &res); err != nil {
			return err
		}
		batch := make([]qVector, 0, len(res.Points))
		for _, p := range res.Points {
			if p.Payload.MemoryID != "" {
				batch = append(batch, qVector{MemoryID: p.Payload.MemoryID, ContentHash: p.Payload.ContentHash, Vector: decodeDenseVector(p.Vector)})
			}
		}
		if err := fn(batch); err != nil {
			return err
		}
		if res.Next == nil || len(res.Points) == 0 {
			return nil
		}
		offset = res.Next
	}
}

// decodeDenseVector decodes either a flat dense array ([...]) or a named
// vector map ({"": [...], "bm25": {...}}).
func decodeDenseVector(raw json.RawMessage) []float32 {
	if len(raw) == 0 {
		return nil
	}
	var flat []float32
	if json.Unmarshal(raw, &flat) == nil {
		return flat
	}
	var named map[string]json.RawMessage
	if json.Unmarshal(raw, &named) == nil {
		if def, ok := named[""]; ok {
			if json.Unmarshal(def, &flat) == nil {
				return flat
			}
		}
	}
	return nil
}

// setPayloads overwrites the metadata of existing points and returns the
// memory ids whose point does not exist.
func (x *Qdrant) setPayloads(ctx context.Context, name string, metas []pointMeta) (missing []string, err error) {
	op := func(m pointMeta) map[string]any {
		return map[string]any{"set_payload": map[string]any{"payload": m.payload(), "points": []string{pointID(m.MemoryID)}}}
	}
	path := "/collections/" + url.PathEscape(name) + "/points/batch?wait=true"
	for start := 0; start < len(metas); start += 256 {
		chunk := metas[start:min(start+256, len(metas))]
		ops := make([]any, len(chunk))
		for i, m := range chunk {
			ops[i] = op(m)
		}
		err := x.do(ctx, http.MethodPost, path, map[string]any{"operations": ops}, nil)
		if err == nil {
			continue
		}
		if !isNotFound(err) {
			return nil, err
		}
		// A point is missing (the batch stops there): one by one.
		for _, m := range chunk {
			err := x.do(ctx, http.MethodPost, path, map[string]any{"operations": []any{op(m)}}, nil)
			switch {
			case isNotFound(err):
				missing = append(missing, m.MemoryID)
			case err != nil:
				return nil, err
			}
		}
	}
	return missing, nil
}

// currentMeta returns the metadata the payload should hold for a space's
// bookkeeping rows whose vector is current, restricted to memoryIDs unless
// nil.
func (x *Qdrant) currentMeta(ctx context.Context, spaceID int64, memoryIDs []string) (map[string]pointMeta, error) {
	out := map[string]pointMeta{}
	const base = `SELECT e.memory_id, m.project_id, e.content_hash, m.kind, m.mode, m.trust
		FROM memory_embeddings e JOIN memories m ON m.id = e.memory_id
		WHERE e.space_id = ? AND m.status = 'active' AND m.content_hash = e.content_hash`
	scan := func(query string, args ...any) error {
		rows, err := x.st.Query(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("index: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var m pointMeta
			if err := rows.Scan(&m.MemoryID, &m.ProjectID, &m.ContentHash, &m.Kind, &m.Mode, &m.Trust); err != nil {
				return err
			}
			out[m.MemoryID] = m
		}
		return rows.Err()
	}
	if memoryIDs == nil {
		return out, scan(base, spaceID)
	}
	for start := 0; start < len(memoryIDs); start += 500 {
		chunk := memoryIDs[start:min(start+500, len(memoryIDs))]
		args := []any{spaceID}
		for _, id := range chunk {
			args = append(args, id)
		}
		if err := scan(base+` AND e.memory_id IN (`+placeholders(len(chunk))+`)`, args...); err != nil {
			return nil, err
		}
	}
	return out, nil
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
	info, err := x.collectionInfo(ctx, name)
	if err != nil {
		return fmt.Errorf("index: qdrant collection %s: %w", name, err)
	}
	if info == nil {
		if err := x.createCollection(ctx, name, s.Model.Dim); err != nil {
			return fmt.Errorf("index: create qdrant collection %s: %w", name, err)
		}
		x.log.Info("index: created qdrant collection", "collection", name, "sparse_vectors", true)
		info = &CollectionInfo{Name: name, Dim: s.Model.Dim, SparseVectors: true}
	}
	if info.Dim != 0 && info.Dim != s.Model.Dim {
		return fmt.Errorf("index: qdrant collection %s has %d dimensions, the model has %d; delete it or use another index.qdrant_collection_prefix",
			name, info.Dim, s.Model.Dim)
	}
	x.sparse.Store(name, info.SparseVectors)
	if !info.SparseVectors {
		x.log.Info("index: qdrant collection has no sparse vectors (v1.0 schema); keyword leg will use SQLite FTS5", "collection", name)
	}
	if err := x.ensurePayloadIndexes(ctx, name, info.PayloadIndexes); err != nil {
		return err
	}
	// Vectors still in SQLite (previous sqlite backend): upload them.
	moved, err := x.uploadSQLiteVectors(ctx, s, name, info.SparseVectors)
	if err != nil {
		return err
	}
	if moved > 0 {
		x.log.Info("index: moved vectors from SQLite to qdrant", "collection", name, "vectors", moved)
	}
	have, err := x.scrollMeta(ctx, name)
	if err != nil {
		return fmt.Errorf("index: list qdrant points: %w", err)
	}
	// Bookkeeping rows without a point are dropped so reindex refills them.
	book, err := x.sqlite().Hashes(ctx, s.ID, nil)
	if err != nil {
		return err
	}
	var missing []string
	for id, h := range book {
		if p, ok := have[id]; !ok || p.ContentHash != h {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		x.log.Warn("index: vectors missing in qdrant; they will be re-embedded", "collection", name, "count", len(missing))
		if err := x.deleteRows(ctx, s.ID, missing); err != nil {
			return err
		}
	}
	// Out-of-date payloads (older versions stored only the project).
	want, err := x.currentMeta(ctx, s.ID, nil)
	if err != nil {
		return err
	}
	var stale []pointMeta
	for id, m := range want {
		if p, ok := have[id]; ok && p != m {
			stale = append(stale, m)
		}
	}
	if len(stale) > 0 {
		if _, err := x.setPayloads(ctx, name, stale); err != nil {
			return fmt.Errorf("index: update qdrant payloads: %w", err)
		}
		x.log.Info("index: updated qdrant payloads", "collection", name, "points", len(stale))
	}
	x.ready.Store(name, true)
	_, _ = x.refreshSpaceCounts(ctx, s.ID)
	return nil
}

func (x *Qdrant) uploadSQLiteVectors(ctx context.Context, s *Space, name string, hasSparse bool) (int, error) {
	total := 0
	for {
		rows, err := x.st.Query(ctx, `SELECT e.memory_id, e.project_id, e.content_hash, e.vector,
				coalesce(m.kind, ''), coalesce(m.mode, ''), coalesce(m.trust, ''), coalesce(m.content, '')
			FROM memory_embeddings e LEFT JOIN memories m ON m.id = e.memory_id
			WHERE e.space_id = ? AND length(e.vector) > 0 LIMIT 512`, s.ID)
		if err != nil {
			return total, err
		}
		var pts []qPoint
		var ids []string
		for rows.Next() {
			var m pointMeta
			var blob []byte
			var content string
			if err := rows.Scan(&m.MemoryID, &m.ProjectID, &m.ContentHash, &blob, &m.Kind, &m.Mode, &m.Trust, &content); err != nil {
				rows.Close()
				return total, err
			}
			ids = append(ids, m.MemoryID)
			if v, ok := decode(blob, s.Model.Dim); ok {
				pts = append(pts, qPoint{ID: pointID(m.MemoryID), Vector: pointVector(v, content, hasSparse), Payload: m.payload()})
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
	name := CollectionName(x.prefix, s.Model)
	hasSparse := x.collectionHasSparse(ctx, name)
	rows, err := x.st.Query(ctx, `SELECT id, project_id, content_hash, kind, mode, trust, content FROM memories WHERE status = 'active' AND id IN (`+
		placeholders(len(args))+`)`, args...)
	if err != nil {
		return 0, err
	}
	project := map[string]string{}
	var pts []qPoint
	for rows.Next() {
		var m pointMeta
		var content string
		if err := rows.Scan(&m.MemoryID, &m.ProjectID, &m.ContentHash, &m.Kind, &m.Mode, &m.Trust, &content); err != nil {
			rows.Close()
			return 0, err
		}
		it := byID[m.MemoryID]
		if m.ContentHash != it.ContentHash {
			continue
		}
		project[m.MemoryID] = m.ProjectID
		pts = append(pts, qPoint{ID: pointID(m.MemoryID), Vector: pointVector(it.Vector, content, hasSparse), Payload: m.payload()})
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(pts) == 0 {
		return 0, nil
	}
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
	if written > 0 {
		x.invalidateCounts(spaceID)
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
	x.invalidateAllCounts()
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
		x.ready.Delete(name)
		x.sparse.Delete(name)
	}
	x.invalidateAllCounts()
	return x.sqlite().Prune(ctx)
}

func (x *Qdrant) searchFilter(name string, f Filter) (map[string]any, bool) {
	must := []any{matchAny("project_id", f.ProjectIDs)}
	// Narrowing on the other fields needs a complete payload, which only a
	// reconcile in this process guarantees (CLI processes skip it).
	if _, ok := x.ready.Load(name); ok {
		for _, c := range []struct {
			key  string
			vals []string
		}{{"kind", f.Kinds}, {"mode", f.Modes}, {"trust", f.Trusts}} {
			if len(c.vals) > 0 {
				must = append(must, matchAny(c.key, c.vals))
			}
		}
	}
	return map[string]any{"must": must}, len(must) > 1
}

func (x *Qdrant) searchDense(ctx context.Context, spaceID int64, name string, vec []float32, f Filter, k int) ([]Hit, error) {
	filter, hasExtra := x.searchFilter(name, f)
	var res []struct {
		Score   float32 `json:"score"`
		Payload struct {
			MemoryID string `json:"memory_id"`
		} `json:"payload"`
	}
	req := map[string]any{
		"vector":       vec,
		"limit":        k,
		"with_payload": []string{"memory_id"},
		"filter":       filter,
	}
	if params := x.searchParams(ctx, spaceID, f, hasExtra, k); params != nil {
		req["params"] = params
	}
	err := x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(name)+"/points/search", req, &res)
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
	return x.searchDense(ctx, spaceID, CollectionName(x.prefix, s.Model), vec, f, k)
}

// HasSparse implements HybridSearcher.
func (x *Qdrant) HasSparse(ctx context.Context, spaceID int64) bool {
	s, err := x.space(ctx, spaceID)
	if err != nil {
		return false
	}
	return x.collectionHasSparse(ctx, CollectionName(x.prefix, s.Model))
}

// SearchHybrid implements HybridSearcher: when the space's Qdrant collection
// has the "bm25" sparse vector slot, it queries both dense cosine and sparse
// IDF-BM25 in a single POST /points/query/batch round trip, preserving separate
// ranked lists and scores for client-side fusion and explainable Signals.
// Legacy v1.0 dense-only collections run dense-only and return usedSparse=false
// so callers fall back to SQLite FTS5.
func (x *Qdrant) SearchHybrid(ctx context.Context, spaceID int64, vec []float32, query string, f Filter, k int) ([]Hit, []Hit, bool, error) {
	if k <= 0 || len(f.ProjectIDs) == 0 || len(vec) == 0 {
		return nil, nil, false, nil
	}
	s, err := x.space(ctx, spaceID)
	if err != nil {
		return nil, nil, false, err
	}
	if len(vec) != s.Model.Dim {
		return nil, nil, false, fmt.Errorf("index: query has %d dimensions, space %d has %d", len(vec), spaceID, s.Model.Dim)
	}
	name := CollectionName(x.prefix, s.Model)
	if !x.collectionHasSparse(ctx, name) {
		dense, err := x.searchDense(ctx, spaceID, name, vec, f, k)
		return dense, nil, false, err
	}
	sv := buildQuerySparse(query)
	if sv.empty() {
		dense, err := x.searchDense(ctx, spaceID, name, vec, f, k)
		return dense, nil, true, err
	}
	filter, hasExtra := x.searchFilter(name, f)
	denseReq := map[string]any{
		"query":        vec,
		"limit":        k,
		"with_payload": []string{"memory_id"},
		"filter":       filter,
	}
	if params := x.searchParams(ctx, spaceID, f, hasExtra, k); params != nil {
		denseReq["params"] = params
	}
	var res []struct {
		Points []struct {
			Score   float32 `json:"score"`
			Payload struct {
				MemoryID string `json:"memory_id"`
			} `json:"payload"`
		} `json:"points"`
	}
	err = x.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(name)+"/points/query/batch", map[string]any{
		"searches": []any{
			denseReq,
			map[string]any{
				"using":        sparseVectorName,
				"query":        sv,
				"limit":        k,
				"with_payload": []string{"memory_id"},
				"filter":       filter,
			},
		},
	}, &res)
	if err != nil {
		return nil, nil, false, fmt.Errorf("index: qdrant hybrid search: %w", err)
	}
	if len(res) != 2 {
		return nil, nil, false, fmt.Errorf("index: qdrant hybrid search: expected 2 batch results, got %d", len(res))
	}
	dense := make([]Hit, 0, len(res[0].Points))
	for _, r := range res[0].Points {
		if r.Payload.MemoryID != "" {
			dense = append(dense, Hit{MemoryID: r.Payload.MemoryID, Score: r.Score})
		}
	}
	sparse := make([]Hit, 0, len(res[1].Points))
	for _, r := range res[1].Points {
		if r.Payload.MemoryID != "" {
			sparse = append(sparse, Hit{MemoryID: r.Payload.MemoryID, Score: r.Score})
		}
	}
	return dense, sparse, true, nil
}

// searchParams chooses Qdrant SearchParams for a query:
//   - Narrowed searches whose filtered projects hold at most exactThreshold
//     vectors use exact scan (params.exact = true) for perfect recall without
//     slowing down broad queries.
//   - Otherwise, an explicit hnswEf (> 0) is sent as params.hnsw_ef.
//   - With hnswEf == 0 (auto), broad searches omit params (fast Qdrant
//     default), while narrowed HNSW searches automatically raise hnsw_ef.
func (x *Qdrant) searchParams(ctx context.Context, spaceID int64, f Filter, hasExtraFilter bool, k int) map[string]any {
	narrowed := hasExtraFilter
	projectTotal := 0
	spaceTotal := 0

	if c, err := x.getSpaceCounts(ctx, spaceID); err == nil && c != nil {
		spaceTotal = c.total
		seen := make(map[string]struct{}, len(f.ProjectIDs))
		for _, pid := range f.ProjectIDs {
			if _, ok := seen[pid]; ok {
				continue
			}
			seen[pid] = struct{}{}
			projectTotal += c.byProject[pid]
		}
		if spaceTotal > 0 && projectTotal < spaceTotal {
			narrowed = true
		}
	} else if err != nil {
		x.log.Debug("index: qdrant count estimate failed", "space_id", spaceID, "err", err)
	}

	if narrowed && x.exactThreshold > 0 && spaceTotal > 0 && projectTotal <= x.exactThreshold {
		return map[string]any{"exact": true}
	}
	if x.hnswEf > 0 {
		return map[string]any{"hnsw_ef": x.hnswEf}
	}
	if narrowed {
		return map[string]any{"hnsw_ef": max(defaultFilteredHNSWEf, 4*k)}
	}
	return nil
}

func (x *Qdrant) getSpaceCounts(ctx context.Context, spaceID int64) (*spaceCounts, error) {
	if x.st == nil {
		return nil, nil
	}
	x.countsMu.RLock()
	c := x.counts[spaceID]
	x.countsMu.RUnlock()
	if c != nil && time.Since(c.at) < spaceCountsTTL {
		return c, nil
	}
	return x.refreshSpaceCounts(ctx, spaceID)
}

func (x *Qdrant) refreshSpaceCounts(ctx context.Context, spaceID int64) (*spaceCounts, error) {
	if x.st == nil {
		return nil, nil
	}
	rows, err := x.st.Query(ctx, `SELECT project_id, count(*) FROM memory_embeddings WHERE space_id = ? GROUP BY project_id`, spaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	c := &spaceCounts{byProject: map[string]int{}, at: time.Now()}
	for rows.Next() {
		var pid string
		var n int
		if err := rows.Scan(&pid, &n); err != nil {
			return nil, err
		}
		c.byProject[pid] = n
		c.total += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	x.countsMu.Lock()
	x.counts[spaceID] = c
	x.countsMu.Unlock()
	return c, nil
}

func (x *Qdrant) invalidateCounts(spaceID int64) {
	x.countsMu.Lock()
	delete(x.counts, spaceID)
	x.countsMu.Unlock()
}

func (x *Qdrant) invalidateAllCounts() {
	x.countsMu.Lock()
	clear(x.counts)
	x.countsMu.Unlock()
}

func matchAny(key string, vals []string) map[string]any {
	return map[string]any{"key": key, "match": map[string]any{"any": vals}}
}

// SyncMetadata implements Index: it rewrites the payload of the memories'
// current points (project, kind, mode, trust). Points found missing lose
// their bookkeeping row, so the memory is embedded again.
func (x *Qdrant) SyncMetadata(ctx context.Context, spaceID int64, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	s, err := x.space(ctx, spaceID)
	if err != nil {
		return err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	want, err := x.currentMeta(ctx, spaceID, memoryIDs)
	if err != nil || len(want) == 0 {
		return err
	}
	metas := make([]pointMeta, 0, len(want))
	for _, m := range want {
		metas = append(metas, m)
	}
	name := CollectionName(x.prefix, s.Model)
	missing, err := x.setPayloads(ctx, name, metas)
	if err != nil {
		return fmt.Errorf("index: qdrant payload: %w", err)
	}
	if len(missing) > 0 {
		x.log.Warn("index: vectors missing in qdrant; they will be re-embedded", "collection", name, "count", len(missing))
		if err := x.deleteRows(ctx, spaceID, missing); err != nil {
			return err
		}
	}
	// The bookkeeping row follows the project too.
	err = x.sqlite().SyncMetadata(ctx, spaceID, memoryIDs)
	x.invalidateCounts(spaceID)
	return err
}

var (
	_ Index          = (*Qdrant)(nil)
	_ HybridSearcher = (*Qdrant)(nil)
)
