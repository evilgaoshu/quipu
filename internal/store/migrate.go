package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Migrations are plain SQL files named NNNN_name.sql in migrations/. They are
// applied in file-name order, each in its own transaction, and recorded in
// schema_migrations together with a checksum.
//
// Number ranges are allocated per work stream so that parallel branches never
// collide (see CLAUDE.md): 0001–0009 core, 0010–0019 retrieval, 0020–0029 API,
// 0030–0039 hooks/extraction, 0040–0049 teams, 0050–0059 web, 0060–0069 v0.3
// (stats, decay, relations).
//
// Because branches merge in any order, a pending migration with a lower number
// than an already-applied one is still applied. Migrations in different ranges
// must therefore only depend on the core range, not on each other.
//
// Never edit a migration that has been merged to main: the checksum check will
// refuse to start against a database where the old version was applied.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

var migrationName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// Migration is a single migration file.
type Migration struct {
	Version  string // "0001"
	Name     string // "identity"
	File     string // "0001_identity.sql"
	SQL      string
	Checksum string
}

// MigrationState describes a migration and whether it has been applied.
type MigrationState struct {
	Migration
	Applied   bool
	AppliedAt time.Time
}

// LoadMigrations reads and validates migration files from fsys (rooted so
// that files are at "migrations/*.sql").
func LoadMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		return nil, fmt.Errorf("store: read migrations: %w", err)
	}
	var out []Migration
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("store: migration %q must be named NNNN_lower_snake.sql", e.Name())
		}
		if prev, dup := seen[m[1]]; dup {
			return nil, fmt.Errorf("store: migrations %q and %q share number %s", prev, e.Name(), m[1])
		}
		seen[m[1]] = e.Name()
		b, err := fs.ReadFile(fsys, "migrations/"+e.Name())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		out = append(out, Migration{
			Version:  m[1],
			Name:     m[2],
			File:     e.Name(),
			SQL:      string(b),
			Checksum: hex.EncodeToString(sum[:]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

// Migrate applies pending embedded migrations and returns the files applied.
func (s *Store) Migrate(ctx context.Context) ([]string, error) {
	return s.migrateFS(ctx, migrationFS)
}

func (s *Store) ensureMigrationsTable(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		name       TEXT NOT NULL,
		checksum   TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`)
	if err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}
	return nil
}

func (s *Store) migrateFS(ctx context.Context, fsys fs.FS) ([]string, error) {
	migs, err := LoadMigrations(fsys)
	if err != nil {
		return nil, err
	}
	if err := s.ensureMigrationsTable(ctx); err != nil {
		return nil, err
	}
	var applied []string
	for _, m := range migs {
		did := false
		err := s.InTx(ctx, func(q *Q) error {
			var sum string
			err := q.db.QueryRowContext(ctx, `SELECT checksum FROM schema_migrations WHERE version = ?`, m.Version).Scan(&sum)
			if err == nil {
				if sum != m.Checksum {
					return fmt.Errorf("store: migration %s was modified after being applied (checksum mismatch); "+
						"migrations are append-only, add a new one instead", m.File)
				}
				return nil
			}
			if _, err := q.db.ExecContext(ctx, m.SQL); err != nil {
				return fmt.Errorf("store: apply %s: %w", m.File, err)
			}
			if _, err := q.db.ExecContext(ctx,
				`INSERT INTO schema_migrations(version, name, checksum, applied_at) VALUES (?, ?, ?, ?)`,
				m.Version, m.Name, m.Checksum, ts(time.Now())); err != nil {
				return fmt.Errorf("store: record %s: %w", m.File, err)
			}
			did = true
			return nil
		})
		if err != nil {
			return applied, err
		}
		if did {
			applied = append(applied, m.File)
		}
	}
	return applied, nil
}

// PendingMigrations returns the embedded migrations that Migrate would apply,
// in order, without changing the database (except creating an empty
// schema_migrations table). It fails like Migrate when an applied migration
// was modified.
func (s *Store) PendingMigrations(ctx context.Context) ([]Migration, error) {
	migs, err := LoadMigrations(migrationFS)
	if err != nil {
		return nil, err
	}
	if err := s.ensureMigrationsTable(ctx); err != nil {
		return nil, err
	}
	sums, err := s.appliedChecksums(ctx)
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, m := range migs {
		sum, ok := sums[m.Version]
		if !ok {
			out = append(out, m)
			continue
		}
		if sum != m.Checksum {
			return nil, fmt.Errorf("store: migration %s was modified after being applied (checksum mismatch); "+
				"migrations are append-only, add a new one instead", m.File)
		}
	}
	return out, nil
}

func (s *Store) appliedChecksums(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var v, sum string
		if err := rows.Scan(&v, &sum); err != nil {
			return nil, err
		}
		out[v] = sum
	}
	return out, rows.Err()
}

// SchemaVersion is the highest applied migration number ("" for a new,
// empty database).
func (s *Store) SchemaVersion(ctx context.Context) (string, error) {
	if err := s.ensureMigrationsTable(ctx); err != nil {
		return "", err
	}
	var v *string
	if err := s.db.QueryRowContext(ctx, `SELECT max(version) FROM schema_migrations`).Scan(&v); err != nil {
		return "", err
	}
	if v == nil {
		return "", nil
	}
	return *v, nil
}

// MigrationStatus lists embedded migrations and whether each has been applied,
// plus versions recorded in the database that this binary does not know.
func (s *Store) MigrationStatus(ctx context.Context) ([]MigrationState, []string, error) {
	migs, err := LoadMigrations(migrationFS)
	if err != nil {
		return nil, nil, err
	}
	if err := s.ensureMigrationsTable(ctx); err != nil {
		return nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT version, applied_at FROM schema_migrations`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	appliedAt := map[string]time.Time{}
	for rows.Next() {
		var v, at string
		if err := rows.Scan(&v, &at); err != nil {
			return nil, nil, err
		}
		appliedAt[v] = parseTS(at)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var out []MigrationState
	known := map[string]bool{}
	for _, m := range migs {
		at, ok := appliedAt[m.Version]
		out = append(out, MigrationState{Migration: m, Applied: ok, AppliedAt: at})
		known[m.Version] = true
	}
	var unknown []string
	for v := range appliedAt {
		if !known[v] {
			unknown = append(unknown, v)
		}
	}
	sort.Strings(unknown)
	return out, unknown, nil
}
