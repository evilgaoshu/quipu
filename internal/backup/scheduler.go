package backup

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

const (
	scheduledPrefix = "quipu-scheduled"
	auditActorID    = "backup"
	auditSucceeded  = "backup.scheduled_succeeded"
	auditFailed     = "backup.scheduled_failed"
)

// SnapshotResult describes a single scheduled snapshot run.
type SnapshotResult struct {
	BackupResult
	Pruned   []string `json:"pruned,omitempty"`
	Retained int      `json:"retained"`
}

// Runner executes scheduled database snapshots while `quipu serve` is running.
type Runner struct {
	st       *store.Store
	cfg      *config.Config
	log      *slog.Logger
	now      func() time.Time
	interval time.Duration // optional fixed interval override for tests
}

// RunnerOption configures NewRunner.
type RunnerOption func(*Runner)

// WithClock overrides the clock used by Runner (primarily for tests).
func WithClock(fn func() time.Time) RunnerOption {
	return func(r *Runner) {
		if fn != nil {
			r.now = fn
		}
	}
}

// WithInterval overrides the schedule wait with a fixed duration (primarily
// for tests).
func WithInterval(d time.Duration) RunnerOption {
	return func(r *Runner) {
		r.interval = d
	}
}

// NewRunner constructs a scheduled snapshot runner.
func NewRunner(st *store.Store, cfg *config.Config, logger *slog.Logger, opts ...RunnerOption) (*Runner, error) {
	if st == nil {
		return nil, errors.New("backup: store is nil")
	}
	if cfg == nil {
		return nil, errors.New("backup: config is nil")
	}
	if logger == nil {
		logger = slog.Default()
	}
	r := &Runner{
		st:  st,
		cfg: cfg,
		log: logger.With("component", "backup"),
		now: time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r, nil
}

// Run runs scheduled snapshots until ctx is cancelled. It returns nil
// immediately when scheduled backups are disabled and no test interval was set.
func (r *Runner) Run(ctx context.Context) error {
	if r.interval <= 0 && !r.cfg.Backup.Enabled() {
		return nil
	}
	for {
		wait, err := r.nextWait()
		if err != nil {
			return err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (r *Runner) nextWait() (time.Duration, error) {
	if r.interval > 0 {
		return r.interval, nil
	}
	now := r.now().UTC()
	next, err := config.NextBackupTime(r.cfg.Backup.Schedule, now)
	if err != nil {
		return 0, err
	}
	d := next.Sub(now)
	if d <= 0 {
		d = time.Second
	}
	return d, nil
}

// RunOnce executes a single scheduled snapshot, enforces retention (`keep`),
// records backup-status.json, logs the outcome, and appends an audit_log entry.
func (r *Runner) RunOnce(ctx context.Context) (*SnapshotResult, error) {
	dir := r.cfg.BackupDir()
	start := r.now().UTC()

	res, err := Backup(ctx, r.cfg, BackupOptions{
		Store:            r.st,
		Out:              dir + string(os.PathSeparator),
		Compress:         r.cfg.Backup.Compress,
		IncludeSecretKey: false, // scheduled snapshots never bundle secret.key
		RecordStatus:     false, // updated below with retained count
		Source:           "scheduled",
		NamePrefix:       scheduledPrefix,
		Now:              r.now,
	})
	if err != nil {
		finished := r.now().UTC()
		durMS := max(int64(0), finished.Sub(start).Milliseconds())
		r.log.Error("scheduled backup failed", "dir", dir, "err", err)
		if stErr := recordStatus(r.cfg.Home, "scheduled", nil, -1, err, finished); stErr != nil {
			r.log.Warn("record backup status failed", "err", stErr)
		}
		r.writeAudit(ctx, auditFailed, dir, map[string]any{
			"dir":         dir,
			"error":       err.Error(),
			"duration_ms": durMS,
		})
		return nil, err
	}

	pruned, retained, pruneErr := pruneScheduled(dir, r.cfg.Backup.Keep)
	if pruneErr != nil {
		r.log.Warn("prune old scheduled backups failed", "dir", dir, "err", pruneErr)
	}
	finished := r.now().UTC()
	if stErr := recordStatus(r.cfg.Home, "scheduled", res, retained, nil, finished); stErr != nil {
		r.log.Warn("record backup status failed", "err", stErr)
	}
	r.log.Info("scheduled backup completed",
		"path", res.Path,
		"size_bytes", res.SizeBytes,
		"compressed", res.Compressed,
		"pruned", len(pruned),
		"retained", retained,
		"duration_ms", res.DurationMS,
	)
	r.writeAudit(ctx, auditSucceeded, filepath.Base(res.Path), map[string]any{
		"path":        res.Path,
		"size_bytes":  res.SizeBytes,
		"compressed":  res.Compressed,
		"pruned":      len(pruned),
		"retained":    retained,
		"duration_ms": res.DurationMS,
	})

	return &SnapshotResult{
		BackupResult: *res,
		Pruned:       pruned,
		Retained:     retained,
	}, nil
}

func (r *Runner) writeAudit(ctx context.Context, action, targetID string, meta map[string]any) {
	err := r.st.InsertAudit(ctx, &store.AuditEntry{
		Actor:      domain.Actor{Type: domain.ActorSystem, ID: auditActorID},
		Action:     action,
		TargetType: "backup",
		TargetID:   targetID,
		Meta:       meta,
	})
	if err != nil {
		r.log.Warn("write backup audit log failed", "action", action, "err", err)
	}
}

// ListScheduled lists managed scheduled snapshots in dir, newest first.
// Unrelated files and manual backups in dir are ignored.
func ListScheduled(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	prefix := scheduledPrefix + "-"
	type item struct {
		path string
		key  string
	}
	var items []item
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		var stem string
		switch {
		case strings.HasSuffix(rest, ".db.gz"):
			stem = strings.TrimSuffix(rest, ".db.gz")
		case strings.HasSuffix(rest, ".db"):
			stem = strings.TrimSuffix(rest, ".db")
		default:
			continue
		}
		if !validScheduledTimestamp(stem) {
			continue
		}
		items = append(items, item{
			path: filepath.Join(dir, name),
			key:  stem,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].key != items[j].key {
			return items[i].key > items[j].key
		}
		return items[i].path > items[j].path
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.path
	}
	return out, nil
}

func validScheduledTimestamp(stem string) bool {
	tsPart := stem
	if idx := strings.IndexByte(stem, '-'); idx > 0 {
		tsPart = stem[:idx]
	}
	_, err := time.Parse(fileTimeLayout, tsPart)
	return err == nil
}

func pruneScheduled(dir string, keep int) (pruned []string, retained int, err error) {
	list, err := ListScheduled(dir)
	if err != nil {
		return nil, 0, err
	}
	if keep <= 0 || len(list) <= keep {
		return nil, len(list), nil
	}
	for _, p := range list[keep:] {
		if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return pruned, len(list) - len(pruned), rmErr
		}
		pruned = append(pruned, p)
	}
	return pruned, len(list) - len(pruned), nil
}
