package index

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

// SQLite is the default Index: vectors in SQLite, brute-force search in
// memory.
type SQLite struct {
	st  *store.Store
	log *slog.Logger

	// mu serialises writes (DB + memory) and lazy loads.
	mu     sync.Mutex
	loaded map[int64]*memSpace
	// remote, when set, holds vectors left in Qdrant by the qdrant backend:
	// EnsureSpace copies them back (see Open).
	remote *Qdrant
}

// NewSQLite returns the SQLite-backed index.
func NewSQLite(st *store.Store, log *slog.Logger) *SQLite {
	if log == nil {
		log = slog.Default()
	}
	return &SQLite{st: st, log: log, loaded: map[int64]*memSpace{}}
}

const spaceCols = `id, provider, model, dim, status, created_at, activated_at, retired_at`

func scanSpace(sc interface{ Scan(...any) error }) (*Space, error) {
	var (
		s                  Space
		status, created    string
		activated, retired sql.NullString
	)
	if err := sc.Scan(&s.ID, &s.Model.Provider, &s.Model.Model, &s.Model.Dim, &status, &created, &activated, &retired); err != nil {
		return nil, err
	}
	s.Status = SpaceStatus(status)
	s.CreatedAt, _ = store.ParseTime(created)
	if activated.Valid {
		t, _ := store.ParseTime(activated.String)
		s.ActivatedAt = &t
	}
	if retired.Valid {
		t, _ := store.ParseTime(retired.String)
		s.RetiredAt = &t
	}
	return &s, nil
}

// Spaces implements Index.
func (x *SQLite) Spaces(ctx context.Context) ([]Space, error) {
	rows, err := x.st.Query(ctx, `SELECT `+spaceCols+`, (SELECT count(*) FROM memory_embeddings e WHERE e.space_id = s.id)
		FROM embedding_spaces s ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("index: list spaces: %w", err)
	}
	defer rows.Close()
	var out []Space
	for rows.Next() {
		var n int
		s, err := scanSpace(scanTail{rows, &n})
		if err != nil {
			return nil, err
		}
		s.Vectors = n
		out = append(out, *s)
	}
	return out, rows.Err()
}

// scanTail appends extra destinations to a Scan call.
type scanTail struct {
	sc   interface{ Scan(...any) error }
	tail any
}

func (s scanTail) Scan(dest ...any) error { return s.sc.Scan(append(dest, s.tail)...) }

func (x *SQLite) getSpace(ctx context.Context, q *store.Q, where string, args ...any) (*Space, error) {
	s, err := scanSpace(q.QueryRow(ctx, `SELECT `+spaceCols+` FROM embedding_spaces WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("index: get space: %w", err)
	}
	return s, nil
}

// Active implements Index.
func (x *SQLite) Active(ctx context.Context) (*Space, error) {
	return x.getSpace(ctx, x.st.Q, `status = 'active'`)
}

// Lookup implements Index.
func (x *SQLite) Lookup(ctx context.Context, m provider.EmbeddingModel) (*Space, error) {
	return x.getSpace(ctx, x.st.Q, `provider = ? AND model = ? AND dim = ?`, m.Provider, m.Model, m.Dim)
}

// EnsureSpace implements Index. Vectors still stored in Qdrant (after
// switching back from the qdrant backend) are copied first.
func (x *SQLite) EnsureSpace(ctx context.Context, m provider.EmbeddingModel) (*Space, error) {
	if m.Provider == "" || m.Model == "" || m.Dim <= 0 {
		return nil, fmt.Errorf("index: invalid embedding model %v", m)
	}
	if err := x.pullFromQdrant(ctx); err != nil {
		return nil, err
	}
	return x.ensureSpace(ctx, m)
}

func (x *SQLite) ensureSpace(ctx context.Context, m provider.EmbeddingModel) (*Space, error) {
	var out *Space
	err := x.st.InTx(ctx, func(q *store.Q) error {
		active, err := x.getSpace(ctx, q, `status = 'active'`)
		if err != nil {
			return err
		}
		s, err := x.getSpace(ctx, q, `provider = ? AND model = ? AND dim = ?`, m.Provider, m.Model, m.Dim)
		if err != nil {
			return err
		}
		now := store.FormatTime(domain.Now())
		switch {
		case s == nil:
			status := SpaceBuilding
			var activated any
			if active == nil {
				status, activated = SpaceActive, now
			}
			if _, err := q.Exec(ctx, `INSERT INTO embedding_spaces (provider, model, dim, status, created_at, updated_at, activated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, m.Provider, m.Model, m.Dim, string(status), now, now, activated); err != nil {
				return fmt.Errorf("index: create space: %w", err)
			}
		case s.Status == SpaceActive:
			out = s
			return nil
		case active == nil:
			if _, err := q.Exec(ctx, `UPDATE embedding_spaces SET status = 'active', activated_at = ?, retired_at = NULL, updated_at = ? WHERE id = ?`,
				now, now, s.ID); err != nil {
				return err
			}
		case s.Status == SpaceRetired:
			if _, err := q.Exec(ctx, `UPDATE embedding_spaces SET status = 'building', retired_at = NULL, updated_at = ? WHERE id = ?`, now, s.ID); err != nil {
				return err
			}
		}
		out, err = x.getSpace(ctx, q, `provider = ? AND model = ? AND dim = ?`, m.Provider, m.Model, m.Dim)
		return err
	})
	return out, err
}

// Activate implements Index.
func (x *SQLite) Activate(ctx context.Context, spaceID int64) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	var retired []int64
	err := x.st.InTx(ctx, func(q *store.Q) error {
		s, err := x.getSpace(ctx, q, `id = ?`, spaceID)
		if err != nil {
			return err
		}
		if s == nil {
			return fmt.Errorf("index: space %d not found", spaceID)
		}
		if s.Status == SpaceActive {
			return nil
		}
		now := store.FormatTime(domain.Now())
		rows, err := q.Query(ctx, `SELECT id FROM embedding_spaces WHERE status = 'active'`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			retired = append(retired, id)
		}
		rows.Close()
		if _, err := q.Exec(ctx, `UPDATE embedding_spaces SET status = 'retired', retired_at = ?, updated_at = ? WHERE status = 'active'`, now, now); err != nil {
			return err
		}
		_, err = q.Exec(ctx, `UPDATE embedding_spaces SET status = 'active', activated_at = ?, retired_at = NULL, updated_at = ? WHERE id = ?`, now, now, spaceID)
		return err
	})
	if err != nil {
		return err
	}
	for _, id := range retired {
		delete(x.loaded, id) // free memory; retired spaces are not searched
	}
	return nil
}

// Retire implements Index.
func (x *SQLite) Retire(ctx context.Context, spaceID int64) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	now := store.FormatTime(domain.Now())
	if _, err := x.st.Exec(ctx, `UPDATE embedding_spaces SET status = 'retired', retired_at = ?, updated_at = ?
		WHERE id = ? AND status = 'building'`, now, now, spaceID); err != nil {
		return fmt.Errorf("index: retire: %w", err)
	}
	delete(x.loaded, spaceID)
	return nil
}

// Prune implements Index.
func (x *SQLite) Prune(ctx context.Context) (spaces, vectors int, err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	err = x.st.InTx(ctx, func(q *store.Q) error {
		if err := q.QueryRow(ctx, `SELECT count(*), (SELECT count(*) FROM memory_embeddings e JOIN embedding_spaces s ON s.id = e.space_id WHERE s.status = 'retired')
			FROM embedding_spaces WHERE status = 'retired'`).Scan(&spaces, &vectors); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM memory_embeddings WHERE space_id IN (SELECT id FROM embedding_spaces WHERE status = 'retired')`); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `DELETE FROM embedding_spaces WHERE status = 'retired'`)
		return err
	})
	if err != nil {
		return 0, 0, fmt.Errorf("index: prune: %w", err)
	}
	return spaces, vectors, nil
}

// Upsert implements Index.
func (x *SQLite) Upsert(ctx context.Context, spaceID int64, items []Item) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	type written struct {
		item    Item
		project string
	}
	var done []written
	dim := 0
	err := x.st.InTx(ctx, func(q *store.Q) error {
		if err := q.QueryRow(ctx, `SELECT dim FROM embedding_spaces WHERE id = ?`, spaceID).Scan(&dim); err != nil {
			return fmt.Errorf("index: space %d: %w", spaceID, err)
		}
		now := store.FormatTime(domain.Now())
		done = done[:0]
		for _, it := range items {
			if len(it.Vector) != dim {
				return fmt.Errorf("index: vector for %s has %d dimensions, space %d has %d", it.MemoryID, len(it.Vector), spaceID, dim)
			}
			var project string
			// Only store vectors of active memories whose content is
			// unchanged since embedding.
			err := q.QueryRow(ctx, `INSERT INTO memory_embeddings (space_id, memory_id, project_id, content_hash, vector, created_at)
				SELECT ?, m.id, m.project_id, m.content_hash, ?, ? FROM memories m
				WHERE m.id = ? AND m.status = 'active' AND m.content_hash = ?
				ON CONFLICT(space_id, memory_id) DO UPDATE SET project_id = excluded.project_id,
					content_hash = excluded.content_hash, vector = excluded.vector, created_at = excluded.created_at
				RETURNING project_id`, spaceID, encode(it.Vector), now, it.MemoryID, it.ContentHash).Scan(&project)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("index: upsert %s: %w", it.MemoryID, err)
			}
			done = append(done, written{it, project})
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if ms := x.loaded[spaceID]; ms != nil {
		ms.mu.Lock()
		for _, w := range done {
			ms.put(w.item.MemoryID, w.project, w.item.Vector)
		}
		ms.mu.Unlock()
	}
	return len(done), nil
}

// Delete implements Index.
func (x *SQLite) Delete(ctx context.Context, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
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
	for _, ms := range x.loaded {
		ms.mu.Lock()
		for _, id := range memoryIDs {
			ms.remove(id)
		}
		ms.mu.Unlock()
	}
	return nil
}

// Hashes implements Index.
func (x *SQLite) Hashes(ctx context.Context, spaceID int64, memoryIDs []string) (map[string]string, error) {
	out := map[string]string{}
	scan := func(query string, args ...any) error {
		rows, err := x.st.Query(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("index: hashes: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, h string
			if err := rows.Scan(&id, &h); err != nil {
				return err
			}
			out[id] = h
		}
		return rows.Err()
	}
	if memoryIDs == nil {
		return out, scan(`SELECT memory_id, content_hash FROM memory_embeddings WHERE space_id = ?`, spaceID)
	}
	for start := 0; start < len(memoryIDs); start += 500 {
		chunk := memoryIDs[start:min(start+500, len(memoryIDs))]
		args := []any{spaceID}
		for _, id := range chunk {
			args = append(args, id)
		}
		if err := scan(`SELECT memory_id, content_hash FROM memory_embeddings WHERE space_id = ? AND memory_id IN (`+
			placeholders(len(chunk))+`)`, args...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SyncMetadata implements Index: the SQLite backend stores only the project
// next to each vector.
func (x *SQLite) SyncMetadata(ctx context.Context, spaceID int64, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	moved := map[string]string{}
	for start := 0; start < len(memoryIDs); start += 500 {
		chunk := memoryIDs[start:min(start+500, len(memoryIDs))]
		args := []any{spaceID}
		for _, id := range chunk {
			args = append(args, id)
		}
		// Read first: almost always nothing changed, and then no write
		// transaction is needed.
		rows, err := x.st.Query(ctx, `SELECT e.memory_id, m.project_id FROM memory_embeddings e JOIN memories m ON m.id = e.memory_id
			WHERE e.space_id = ? AND e.memory_id IN (`+placeholders(len(chunk))+`) AND e.project_id <> m.project_id`, args...)
		if err != nil {
			return fmt.Errorf("index: sync metadata: %w", err)
		}
		for rows.Next() {
			var id, project string
			if err := rows.Scan(&id, &project); err != nil {
				rows.Close()
				return err
			}
			moved[id] = project
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if len(moved) > 0 {
		err := x.st.InTx(ctx, func(q *store.Q) error {
			for id, project := range moved {
				if _, err := q.Exec(ctx, `UPDATE memory_embeddings SET project_id = ? WHERE space_id = ? AND memory_id = ?`,
					project, spaceID, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("index: sync metadata: %w", err)
		}
	}
	if ms := x.loaded[spaceID]; ms != nil && len(moved) > 0 {
		ms.mu.Lock()
		for id, project := range moved {
			ms.setProject(id, project)
		}
		ms.mu.Unlock()
	}
	return nil
}

// pullFromQdrant copies the vectors that the qdrant backend left in Qdrant
// (bookkeeping rows with an empty vector) into SQLite. Rows whose point is
// missing or stale are dropped so that reindexing embeds them again. When
// Qdrant cannot be read nothing is dropped and the error says what to do.
func (x *SQLite) pullFromQdrant(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.remote == nil {
		return nil
	}
	rows, err := x.st.Query(ctx, `SELECT DISTINCT space_id FROM memory_embeddings WHERE length(vector) = 0`)
	if err != nil {
		return fmt.Errorf("index: %w", err)
	}
	var spaceIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		spaceIDs = append(spaceIDs, id)
	}
	rows.Close()
	for _, id := range spaceIDs {
		s, err := x.getSpace(ctx, x.st.Q, `id = ?`, id)
		if err != nil {
			return err
		}
		if s == nil {
			continue
		}
		copied, dropped, err := x.pullSpace(ctx, s)
		if err != nil {
			return fmt.Errorf("index: copy vectors back from qdrant (%s): %w; start Qdrant, or unset index.qdrant_url to re-embed them instead", x.remote.base, err)
		}
		delete(x.loaded, s.ID)
		x.log.Info("index: copied vectors from qdrant to SQLite", "space", s.ID, "model", s.Model.String(),
			"copied", copied, "missing", dropped)
	}
	x.remote = nil
	return nil
}

func (x *SQLite) pullSpace(ctx context.Context, s *Space) (copied, dropped int, err error) {
	name := CollectionName(x.remote.prefix, s.Model)
	exists, err := x.remote.collectionExists(ctx, name)
	if err != nil {
		return 0, 0, err
	}
	if exists {
		err = x.remote.scrollVectors(ctx, name, func(batch []qVector) error {
			return x.st.InTx(ctx, func(q *store.Q) error {
				for _, v := range batch {
					if len(v.Vector) != s.Model.Dim {
						continue
					}
					res, err := q.Exec(ctx, `UPDATE memory_embeddings SET vector = ?
						WHERE space_id = ? AND memory_id = ? AND content_hash = ? AND length(vector) = 0`,
						encode(v.Vector), s.ID, v.MemoryID, v.ContentHash)
					if err != nil {
						return err
					}
					n, _ := res.RowsAffected()
					copied += int(n)
				}
				return nil
			})
		})
		if err != nil {
			return 0, 0, err
		}
	}
	res, err := x.st.Exec(ctx, `DELETE FROM memory_embeddings WHERE space_id = ? AND length(vector) = 0`, s.ID)
	if err != nil {
		return 0, 0, err
	}
	n, _ := res.RowsAffected()
	return copied, int(n), nil
}

// Search implements Index.
func (x *SQLite) Search(ctx context.Context, spaceID int64, vec []float32, f Filter, k int) ([]Hit, error) {
	if k <= 0 || len(f.ProjectIDs) == 0 || len(vec) == 0 {
		return nil, nil
	}
	ms, err := x.space(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	if len(vec) != ms.dim {
		return nil, fmt.Errorf("index: query has %d dimensions, space %d has %d", len(vec), spaceID, ms.dim)
	}
	return ms.search(vec, f.ProjectIDs, k), nil
}

// space returns the in-memory space, loading it on first use.
func (x *SQLite) space(ctx context.Context, spaceID int64) (*memSpace, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if ms := x.loaded[spaceID]; ms != nil {
		return ms, nil
	}
	start := time.Now()
	var dim int
	if err := x.st.QueryRow(ctx, `SELECT dim FROM embedding_spaces WHERE id = ?`, spaceID).Scan(&dim); err != nil {
		return nil, fmt.Errorf("index: space %d: %w", spaceID, err)
	}
	ms := newMemSpace(dim)
	rows, err := x.st.Query(ctx, `SELECT memory_id, project_id, vector FROM memory_embeddings WHERE space_id = ?`, spaceID)
	if err != nil {
		return nil, fmt.Errorf("index: load space %d: %w", spaceID, err)
	}
	defer rows.Close()
	skipped := 0
	for rows.Next() {
		var (
			id, project string
			blob        []byte
		)
		if err := rows.Scan(&id, &project, &blob); err != nil {
			return nil, err
		}
		v, ok := decode(blob, dim)
		if !ok {
			skipped++
			continue
		}
		ms.put(id, project, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if skipped > 0 {
		x.log.Warn("index: skipped malformed vectors", "space", spaceID, "count", skipped)
	}
	x.loaded[spaceID] = ms
	x.log.Debug("index: loaded space", "space", spaceID, "vectors", len(ms.ids), "took", time.Since(start))
	return ms, nil
}

func encode(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

func decode(b []byte, dim int) ([]float32, bool) {
	if len(b) != 4*dim {
		return nil, false
	}
	v := make([]float32, dim)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v, true
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
