// Package store owns the SQLite database: opening it with the right pragmas,
// running the embedded migrations, and the repository methods used by the
// domain services.
//
// Repository methods live on *Q so they can run either directly against the
// database (Store embeds a *Q) or inside a transaction (Store.InTx). Group new
// methods in a file per aggregate (memories.go, sessions.go, ...).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Options configure Open.
type Options struct {
	// BusyTimeout is SQLite's busy_timeout (default 5s).
	BusyTimeout time.Duration
	// MaxOpenConns bounds the connection pool (default 8).
	MaxOpenConns int
	// SkipMigrate opens the database without applying migrations.
	SkipMigrate bool
	// SkipBackup migrates without the automatic pre-migration backup
	// (BackupPath, keeping BackupsKept copies).
	SkipBackup bool
}

// Store is the SQLite-backed store.
type Store struct {
	*Q
	db     *sql.DB
	path   string
	opened OpenReport
}

// OpenReport describes what Open did to the database.
type OpenReport struct {
	// Applied lists the migration files applied by Open.
	Applied []string
	// Backup is the pre-migration backup written by Open ("" if none).
	Backup string
}

// OpenReport returns what Open did (migrations applied, backup written).
func (s *Store) OpenReport() OpenReport { return s.opened }

// dbtx is satisfied by *sql.DB and *sql.Tx.
type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Q carries the repository methods. Obtain one from Store (non-transactional)
// or from the callback of Store.InTx.
type Q struct {
	db dbtx
}

// Open opens (creating if necessary) the database at path, applies pragmas
// (WAL, foreign keys, busy timeout) and runs pending migrations.
func Open(ctx context.Context, path string, opts Options) (*Store, error) {
	if opts.BusyTimeout <= 0 {
		opts.BusyTimeout = 5 * time.Second
	}
	if opts.MaxOpenConns <= 0 {
		opts.MaxOpenConns = 8
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("store: create directory: %w", err)
	}
	q := url.Values{}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", opts.BusyTimeout.Milliseconds()))
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	// Take the write lock at BEGIN so concurrent writers queue on busy_timeout
	// instead of failing with SQLITE_BUSY on lock upgrade.
	q.Set("_txlock", "immediate")
	dsn := "file:" + filepath.ToSlash(path) + "?" + q.Encode()

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(opts.MaxOpenConns)
	db.SetMaxIdleConns(opts.MaxOpenConns)
	db.SetConnMaxIdleTime(5 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	// The data file can contain private notes; keep it private.
	_ = os.Chmod(path, 0o600)

	s := &Store{Q: &Q{db: db}, db: db, path: path}
	if !opts.SkipMigrate {
		if !opts.SkipBackup {
			b, err := s.backupBeforeMigrate(ctx)
			if err != nil {
				db.Close()
				return nil, err
			}
			s.opened.Backup = b
		}
		applied, err := s.Migrate(ctx)
		if err != nil {
			db.Close()
			if s.opened.Backup != "" {
				return nil, fmt.Errorf("%w (the database before this attempt is in %s)", err, s.opened.Backup)
			}
			return nil, err
		}
		s.opened.Applied = applied
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the underlying handle for packages that need raw SQL (search,
// jobs). Prefer adding repository methods on Q.
func (s *Store) DB() *sql.DB { return s.db }

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// InTx runs fn inside a write transaction (BEGIN IMMEDIATE). The transaction
// is committed if fn returns nil and rolled back otherwise.
func (s *Store) InTx(ctx context.Context, fn func(q *Q) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(&Q{db: tx}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// Exec exposes ExecContext on Q for packages that own their own tables.
func (q *Q) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.db.ExecContext(ctx, query, args...)
}

// Query exposes QueryContext on Q for packages that own their own tables.
func (q *Q) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return q.db.QueryContext(ctx, query, args...)
}

// QueryRow exposes QueryRowContext on Q for packages that own their own tables.
func (q *Q) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return q.db.QueryRowContext(ctx, query, args...)
}

// ---- helpers ----

// TimeLayout is the storage format of all timestamps (UTC, millisecond precision).
const TimeLayout = "2006-01-02T15:04:05.000Z"

// FormatTime formats t for storage.
func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// ParseTime parses a stored timestamp.
func ParseTime(s string) (time.Time, error) { return time.Parse(TimeLayout, s) }

func ts(t time.Time) string { return FormatTime(t) }

func tsPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return FormatTime(*t)
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func parseTS(s string) time.Time {
	t, err := ParseTime(s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func parseNullTS(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTS(ns.String)
	return &t
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func toJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// placeholders returns "?,?,?" for n arguments.
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func anySlice[T any](in []T) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

// SQLite extended result codes for constraint violations.
const (
	codeConstraint           = 19
	codeConstraintUnique     = 2067
	codeConstraintPrimaryKey = 1555
	codeConstraintForeignKey = 787
)

// mapErr translates driver errors into domain errors. what names the entity
// for messages ("project", "agent", ...).
func mapErr(err error, what string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NotFoundf("%s not found", what)
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case codeConstraintUnique, codeConstraintPrimaryKey:
			return domain.Conflictf("%s already exists", what)
		case codeConstraintForeignKey:
			return domain.Invalidf("%s references a missing or protected row", what)
		}
		if se.Code()&0xff == codeConstraint {
			return domain.Invalidf("%s violates a constraint: %v", what, se)
		}
	}
	return fmt.Errorf("store: %s: %w", what, err)
}

// IsConstraint reports whether err is any SQLite constraint violation.
func IsConstraint(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == codeConstraint
}
