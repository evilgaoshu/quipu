package digestreplay

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

type review struct{ domain.Review }

type version struct {
	at     time.Time
	memory *domain.Memory
}

type storedVector struct {
	hash string
	v    []float32
}

type data struct {
	at        time.Duration
	dedupe    float64
	reviews   []*review // oldest first
	signalled int
	end       time.Time // last thing that happened to a review or memory
	current   map[string]*domain.Memory
	versions  map[string][]version // oldest first
	byProject map[string][]string  // memory ids
	vectors   map[string]storedVector
	termCache map[string]map[string]bool
}

// openReadOnly opens the database without any way to change it. Without a
// write-ahead log the file is opened as immutable, so that not even the
// sidecar files are created; with one, it has to be read too.
func openReadOnly(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(abs); err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("database file not found")
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "query_only(1)")
	if st, err := os.Stat(abs + "-wal"); errors.Is(err, os.ErrNotExist) || err == nil && st.Size() == 0 {
		q.Set("immutable", "1")
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: q.Encode()}
	return sql.Open("sqlite", u.String())
}

// parseTime does not quote the value in its error: nothing from the database
// may reach the output.
func parseTime(s string) (time.Time, error) {
	t, err := store.ParseTime(s)
	if err != nil {
		return time.Time{}, errors.New("unreadable timestamp in database")
	}
	return t, nil
}

func query(ctx context.Context, db *sql.DB, q string, row func(*sql.Rows) error, args ...any) error {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func load(ctx context.Context, o Options) (*data, error) {
	db, err := openReadOnly(o.DBPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	d := &data{
		at: o.At, dedupe: o.Thresholds.Dedupe,
		current: map[string]*domain.Memory{}, versions: map[string][]version{}, byProject: map[string][]string{},
		vectors: map[string]storedVector{}, termCache: map[string]map[string]bool{},
	}
	seen := func(t time.Time) {
		if t.After(d.end) {
			d.end = t
		}
	}
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"reviews", func() error { return d.loadReviews(ctx, db, o, seen) }},
		{"memories", func() error { return d.loadMemories(ctx, db) }},
		{"memory versions", func() error { return d.loadVersions(ctx, db, seen) }},
		{"embeddings", func() error { return d.loadVectors(ctx, db) }},
	} {
		if err := step.run(); err != nil {
			return nil, fmt.Errorf("read %s: %w", step.name, err)
		}
	}
	return d, nil
}

func (d *data) loadReviews(ctx context.Context, db *sql.DB, o Options, seen func(time.Time)) error {
	return query(ctx, db, `SELECT id, project_id, COALESCE(memory_id, ''), op, proposed, COALESCE(base_version, 0),
		reason, status, COALESCE(decided_by, ''), decided_at, created_at FROM reviews ORDER BY created_at, id`,
		func(rows *sql.Rows) error {
			var (
				r                         review
				proposed, status, created string
				decided                   sql.NullString
			)
			if err := rows.Scan(&r.ID, &r.ProjectID, &r.MemoryID, &r.Op, &proposed, &r.BaseVersion,
				&r.Reason, &status, &r.DecidedBy, &decided, &created); err != nil {
				return err
			}
			r.Status, r.Proposed = domain.ReviewStatus(status), json.RawMessage(proposed)
			var err error
			if r.CreatedAt, err = parseTime(created); err != nil {
				return err
			}
			seen(r.CreatedAt)
			if decided.Valid {
				t, err := parseTime(decided.String)
				if err != nil {
					return err
				}
				r.DecidedAt = &t
				seen(t)
			}
			var p map[string]json.RawMessage
			if json.Unmarshal(r.Proposed, &p) == nil && string(p["signals"]) == "1" {
				d.signalled++
			}
			if o.AssumeSignals {
				r.Proposed = assumeSignals(r.Proposed, r.Reason)
			}
			d.reviews = append(d.reviews, &r)
			return nil
		})
}

func (d *data) loadMemories(ctx context.Context, db *sql.DB) error {
	return query(ctx, db, `SELECT id, project_id, content, kind, mode, status, trust, scope, source_harness, source_repo,
		source_branch, source_cwd, source_excerpt, expires_at, version, created_at FROM memories ORDER BY created_at, id`,
		func(rows *sql.Rows) error {
			var (
				m                                    domain.Memory
				kind, mode, status, trust, scope, at string
				expires                              sql.NullString
			)
			if err := rows.Scan(&m.ID, &m.ProjectID, &m.Content, &kind, &mode, &status, &trust, &scope, &m.Source.Harness,
				&m.Source.Repo, &m.Source.Branch, &m.Source.Cwd, &m.Source.Excerpt, &expires, &m.Version, &at); err != nil {
				return err
			}
			m.Kind, m.Mode = domain.MemoryKind(kind), domain.MemoryMode(mode)
			m.Status, m.Trust = domain.MemoryStatus(status), domain.Trust(trust)
			m.ContentHash = domain.ContentHash(m.Content)
			if json.Unmarshal([]byte(scope), &m.Scope) != nil {
				return errors.New("unreadable scope in database")
			}
			var err error
			if m.CreatedAt, err = parseTime(at); err != nil {
				return err
			}
			if expires.Valid {
				t, err := parseTime(expires.String)
				if err != nil {
					return err
				}
				m.ExpiresAt = &t
			}
			d.current[m.ID] = &m
			d.byProject[m.ProjectID] = append(d.byProject[m.ProjectID], m.ID)
			return nil
		})
}

func (d *data) loadVersions(ctx context.Context, db *sql.DB, seen func(time.Time)) error {
	return query(ctx, db, `SELECT memory_id, snapshot, created_at FROM memory_versions ORDER BY memory_id, version`,
		func(rows *sql.Rows) error {
			var id, snapshot, created string
			if err := rows.Scan(&id, &snapshot, &created); err != nil {
				return err
			}
			cur := d.current[id]
			if cur == nil {
				return nil
			}
			m := &domain.Memory{}
			if json.Unmarshal([]byte(snapshot), m) != nil {
				return errors.New("unreadable version snapshot in database")
			}
			at, err := parseTime(created)
			if err != nil {
				return err
			}
			seen(at)
			m.ID, m.ContentHash = id, domain.ContentHash(m.Content)
			// Snapshots of session memories carry no excerpt.
			if m.Source.Excerpt == "" {
				m.Source.Excerpt = cur.Source.Excerpt
			}
			d.versions[id] = append(d.versions[id], version{at, m})
			return nil
		})
}

// loadVectors reads the active embedding space. Qdrant deployments keep empty
// vectors here, which are skipped.
func (d *data) loadVectors(ctx context.Context, db *sql.DB) error {
	return query(ctx, db, `SELECT e.memory_id, e.content_hash, e.vector, s.dim FROM memory_embeddings e
		JOIN embedding_spaces s ON s.id = e.space_id WHERE s.status = 'active'`,
		func(rows *sql.Rows) error {
			var (
				id, hash string
				blob     []byte
				dim      int
			)
			if err := rows.Scan(&id, &hash, &blob, &dim); err != nil {
				return err
			}
			if dim <= 0 || len(blob) != 4*dim {
				return nil
			}
			v := make([]float32, dim)
			for i := range v {
				v[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[4*i:]))
			}
			d.vectors[id] = storedVector{hash, v}
			return nil
		})
}

// memoryAt is the memory as it was at t (strictly before t if before), from
// its version history; nil if it did not exist yet.
func (d *data) memoryAt(id string, t time.Time, before bool) *domain.Memory {
	ok := func(at time.Time) bool { return at.Before(t) || !before && at.Equal(t) }
	vs := d.versions[id]
	if len(vs) == 0 {
		if m := d.current[id]; m != nil && ok(m.CreatedAt) {
			return m
		}
		return nil
	}
	for i := len(vs) - 1; i >= 0; i-- {
		if ok(vs[i].at) {
			return vs[i].memory
		}
	}
	return nil
}

// vector returns the stored vector of m's content, or nil.
func (d *data) vector(m *domain.Memory) []float32 {
	v, ok := d.vectors[m.ID]
	if !ok || v.hash != m.ContentHash {
		return nil
	}
	return v.v
}

// dot is the cosine similarity of the stored (normalised) vectors; NaN, which
// sends the item to a person, if they cannot be compared.
func dot(a, b []float32) float64 {
	if len(a) != len(b) {
		return math.NaN()
	}
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return float64(s)
}
