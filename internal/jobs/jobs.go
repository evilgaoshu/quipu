// Package jobs is the background job queue backed by the jobs table
// (migration 0006) and an in-process worker.
//
// Semantics:
//
//   - Enqueue writes a job with the caller's *store.Q, normally inside the
//     transaction of the change that needs it (outbox): the job exists if
//     and only if the change committed. A non-empty DedupeKey coalesces: at
//     most one queued or running job per key (later enqueues are no-ops).
//   - Workers claim ready jobs (status 'queued' and run_after <= now, highest
//     priority first) by setting status 'running', locked_by and locked_at,
//     and incrementing attempts, in one statement. While a handler runs, the
//     worker renews locked_at; a 'running' job whose lease (locked_at) is
//     older than the visibility timeout belongs to a crashed process and is
//     claimed again.
//   - A handler error re-queues the job with exponential backoff
//     (BaseBackoff * 2^(attempts-1), capped at MaxBackoff, with jitter) until
//     max_attempts is reached; then the job is 'failed' (dead letter, kept
//     for inspection). Permanent(err) fails it immediately.
//   - On shutdown (context cancelled) in-flight jobs are put back to
//     'queued' without consuming an attempt.
//   - Finished ('done') jobs are deleted after RetainDone, failed ones
//     after 30 days.
//
// Handlers are registered by job type; batch handlers receive up to
// MaxBatch claimed jobs of their type at once (the index worker embeds a
// batch in one provider call).
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Status values of the jobs table.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusDone      = "done"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Job is a unit of background work.
type Job struct {
	ID          int64
	Type        string
	Payload     json.RawMessage
	DedupeKey   string
	RunAfter    time.Time // zero: now
	Priority    int       // higher runs first
	MaxAttempts int       // 0: Options.MaxAttempts
	// Attempts is the number of the current attempt (1-based) when passed
	// to a handler.
	Attempts int
}

// Handler executes one job.
type Handler func(ctx context.Context, j *Job) error

// BatchHandler executes several jobs of one type and returns one error per
// job (nil for success), or a single error applying to all.
type BatchHandler func(ctx context.Context, jobs []*Job) ([]error, error)

// Options tune the queue. Zero values use the defaults.
type Options struct {
	Workers           int           // concurrent workers (default 2)
	PollInterval      time.Duration // idle poll interval (default 500ms)
	VisibilityTimeout time.Duration // lease length (default 2m)
	MaxAttempts       int           // default per job (default 5)
	BaseBackoff       time.Duration // default 2s
	MaxBackoff        time.Duration // default 10m
	RetainDone        time.Duration // default 72h
}

func (o Options) withDefaults() Options {
	if o.Workers <= 0 {
		o.Workers = 2
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 500 * time.Millisecond
	}
	if o.VisibilityTimeout <= 0 {
		o.VisibilityTimeout = 2 * time.Minute
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 5
	}
	if o.BaseBackoff <= 0 {
		o.BaseBackoff = 2 * time.Second
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 10 * time.Minute
	}
	if o.RetainDone <= 0 {
		o.RetainDone = 72 * time.Hour
	}
	return o
}

type registration struct {
	single   Handler
	batch    BatchHandler
	maxBatch int
}

// Queue is the job queue and worker pool.
type Queue struct {
	st   *store.Store
	log  *slog.Logger
	opts Options
	id   string

	mu       sync.RWMutex
	handlers map[string]registration
	notify   chan struct{}
	now      func() time.Time
}

// New returns a queue.
func New(st *store.Store, log *slog.Logger, opts Options) *Queue {
	if log == nil {
		log = slog.Default()
	}
	host, _ := os.Hostname()
	return &Queue{
		st: st, log: log.With("component", "jobs"), opts: opts.withDefaults(),
		id:       fmt.Sprintf("%s:%d:%s", host, os.Getpid(), domain.NewID()[20:]),
		handlers: map[string]registration{},
		notify:   make(chan struct{}, 1),
		now:      domain.Now,
	}
}

// Handle registers the handler for a job type.
func (q *Queue) Handle(typ string, h Handler) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handlers[typ] = registration{single: h}
}

// HandleBatch registers a batch handler for a job type.
func (q *Queue) HandleBatch(typ string, maxBatch int, h BatchHandler) {
	if maxBatch <= 0 {
		maxBatch = 1
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handlers[typ] = registration{batch: h, maxBatch: maxBatch}
}

// Types lists registered job types.
func (q *Queue) types() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]string, 0, len(q.handlers))
	for t := range q.handlers {
		out = append(out, t)
	}
	return out
}

// Enqueue adds a job using tx (nil: outside any transaction). It reports
// whether a row was inserted (false when a job with the same DedupeKey is
// already queued or running).
func (q *Queue) Enqueue(ctx context.Context, tx *store.Q, j Job) (bool, error) {
	if tx == nil {
		tx = q.st.Q
	}
	if strings.TrimSpace(j.Type) == "" {
		return false, errors.New("jobs: type is required")
	}
	payload := j.Payload
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	if !json.Valid(payload) {
		return false, errors.New("jobs: payload is not valid JSON")
	}
	maxAttempts := j.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = q.opts.MaxAttempts
	}
	now := q.now()
	runAfter := j.RunAfter
	if runAfter.IsZero() || runAfter.Before(now) {
		runAfter = now
	}
	var dedupe any
	if j.DedupeKey != "" {
		dedupe = j.DedupeKey
	}
	res, err := tx.Exec(ctx, `INSERT INTO jobs (type, payload, status, priority, attempts, max_attempts, run_after, dedupe_key, created_at, updated_at)
		VALUES (?, ?, 'queued', ?, 0, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		j.Type, string(payload), j.Priority, maxAttempts, store.FormatTime(runAfter), dedupe, store.FormatTime(now), store.FormatTime(now))
	if err != nil {
		return false, fmt.Errorf("jobs: enqueue %s: %w", j.Type, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Notify wakes idle workers (e.g. right after enqueueing outside a
// transaction). Safe to call from anywhere; never blocks.
func (q *Queue) Notify() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// Run runs the worker pool until ctx is cancelled. Register it with
// app.AddBackground.
func (q *Queue) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for i := 0; i < q.opts.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.workerLoop(ctx)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		q.sweepLoop(ctx)
	}()
	wg.Wait()
	return nil
}

func (q *Queue) workerLoop(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-q.notify:
			// Let the enqueuing transaction commit.
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
		n, err := q.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			q.log.Error("job worker", "err", err)
		}
		next := q.opts.PollInterval
		if n > 0 {
			next = 0 // more may be ready
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(next)
	}
}

func (q *Queue) sweepLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := q.sweep(ctx); err != nil && ctx.Err() == nil {
			q.log.Warn("job sweep", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (q *Queue) sweep(ctx context.Context) error {
	cutoff := store.FormatTime(q.now().Add(-q.opts.RetainDone))
	if _, err := q.st.Exec(ctx, `DELETE FROM jobs WHERE status IN ('done', 'cancelled') AND finished_at < ?`, cutoff); err != nil {
		return err
	}
	// Dead letters are kept longer for inspection (`quipu doctor`).
	failedCutoff := store.FormatTime(q.now().Add(-30 * 24 * time.Hour))
	_, err := q.st.Exec(ctx, `DELETE FROM jobs WHERE status = 'failed' AND finished_at < ?`, failedCutoff)
	return err
}

// RunOnce claims and runs one batch of ready jobs and returns how many it
// processed. Exported for tests and synchronous callers.
func (q *Queue) RunOnce(ctx context.Context) (int, error) {
	types := q.types()
	if len(types) == 0 {
		return 0, nil
	}
	claimed, err := q.claim(ctx, types)
	if err != nil || len(claimed) == 0 {
		return 0, err
	}
	q.runClaimed(ctx, claimed)
	return len(claimed), nil
}

// claim atomically takes the highest-priority ready job and, if its type
// has a batch handler, more ready jobs of the same type.
func (q *Queue) claim(ctx context.Context, types []string) ([]*Job, error) {
	now := q.now()
	nowS := store.FormatTime(now)
	stale := store.FormatTime(now.Add(-q.opts.VisibilityTimeout))
	typeArgs := make([]any, len(types))
	for i, t := range types {
		typeArgs[i] = t
	}
	var out []*Job
	err := q.st.InTx(ctx, func(tx *store.Q) error {
		// A job whose lease expired on its last attempt (the process died
		// every time) goes to the dead letter state instead of looping.
		if _, err := tx.Exec(ctx, `UPDATE jobs SET status = 'failed', locked_by = NULL, locked_at = NULL,
			last_error = 'lease expired on the last attempt (worker crashed or hung)', finished_at = ?, updated_at = ?
			WHERE status = 'running' AND locked_at < ? AND attempts >= max_attempts`, nowS, nowS, stale); err != nil {
			return err
		}
		ready := `type IN (` + placeholders(len(types)) + `) AND
			((status = 'queued' AND run_after <= ?) OR (status = 'running' AND locked_at < ?))`
		args := append(append([]any{}, typeArgs...), nowS, stale)
		var (
			firstID int64
			typ     string
		)
		err := tx.QueryRow(ctx, `SELECT id, type FROM jobs WHERE `+ready+`
			ORDER BY priority DESC, run_after, id LIMIT 1`, args...).Scan(&firstID, &typ)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		limit := 1
		q.mu.RLock()
		if r := q.handlers[typ]; r.batch != nil {
			limit = r.maxBatch
		}
		q.mu.RUnlock()
		rows, err := tx.Query(ctx, `UPDATE jobs SET status = 'running', attempts = attempts + 1, locked_by = ?, locked_at = ?, updated_at = ?
			WHERE id IN (SELECT id FROM jobs WHERE type = ? AND
				((status = 'queued' AND run_after <= ?) OR (status = 'running' AND locked_at < ?))
				ORDER BY priority DESC, run_after, id LIMIT ?)
			RETURNING id, type, payload, COALESCE(dedupe_key, ''), priority, attempts, max_attempts`,
			q.id, nowS, nowS, typ, nowS, stale, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				j       Job
				payload string
			)
			if err := rows.Scan(&j.ID, &j.Type, &payload, &j.DedupeKey, &j.Priority, &j.Attempts, &j.MaxAttempts); err != nil {
				return err
			}
			j.Payload = json.RawMessage(payload)
			out = append(out, &j)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("jobs: claim: %w", err)
	}
	return out, nil
}

func (q *Queue) runClaimed(ctx context.Context, claimed []*Job) {
	q.mu.RLock()
	reg := q.handlers[claimed[0].Type]
	q.mu.RUnlock()

	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	go q.heartbeat(hbCtx, claimed)

	errs := make([]error, len(claimed))
	switch {
	case reg.batch != nil:
		perJob, all := safeBatch(ctx, reg.batch, claimed)
		for i := range errs {
			switch {
			case all != nil:
				errs[i] = all
			case i < len(perJob):
				errs[i] = perJob[i]
			}
		}
	case reg.single != nil:
		for i, j := range claimed {
			errs[i] = safeSingle(ctx, reg.single, j)
		}
	default:
		for i := range errs {
			errs[i] = Permanent(fmt.Errorf("no handler for job type %q", claimed[0].Type))
		}
	}
	stopHB()

	// Record outcomes even if ctx was cancelled mid-run.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for i, j := range claimed {
		if err := q.finish(fctx, ctx, j, errs[i]); err != nil {
			q.log.Error("jobs: record result", "job", j.ID, "type", j.Type, "err", err)
		}
	}
}

func safeSingle(ctx context.Context, h Handler, j *Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return h(ctx, j)
}

func safeBatch(ctx context.Context, h BatchHandler, js []*Job) (per []error, all error) {
	defer func() {
		if p := recover(); p != nil {
			all = fmt.Errorf("panic: %v", p)
		}
	}()
	return h(ctx, js)
}

func (q *Queue) heartbeat(ctx context.Context, js []*Job) {
	every := q.opts.VisibilityTimeout / 3
	t := time.NewTicker(every)
	defer t.Stop()
	ids := make([]any, 0, len(js)+1)
	ids = append(ids, "")
	for _, j := range js {
		ids = append(ids, j.ID)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			ids[0] = store.FormatTime(q.now())
			args := append(append([]any{}, ids...), q.id)
			if _, err := q.st.Exec(ctx, `UPDATE jobs SET locked_at = ? WHERE id IN (`+placeholders(len(js))+`)
				AND status = 'running' AND locked_by = ?`, args...); err != nil && ctx.Err() == nil {
				q.log.Warn("jobs: heartbeat", "err", err)
			}
		}
	}
}

// finish records a job outcome. runCtx is the context the handler ran
// with: if it was cancelled, the job is released without using an attempt.
func (q *Queue) finish(ctx, runCtx context.Context, j *Job, herr error) error {
	now := store.FormatTime(q.now())
	owned := ` WHERE id = ? AND status = 'running' AND locked_by = ?`
	switch {
	case herr == nil:
		_, err := q.st.Exec(ctx, `UPDATE jobs SET status = 'done', locked_by = NULL, locked_at = NULL, last_error = '',
			finished_at = ?, updated_at = ?`+owned, now, now, j.ID, q.id)
		return err
	case runCtx.Err() != nil:
		_, err := q.st.Exec(ctx, `UPDATE jobs SET status = 'queued', attempts = max(attempts - 1, 0), locked_by = NULL, locked_at = NULL,
			updated_at = ?`+owned, now, j.ID, q.id)
		return err
	}
	msg := truncate(herr.Error(), 1000)
	if IsPermanent(herr) || j.Attempts >= j.MaxAttempts {
		q.log.Warn("job failed", "job", j.ID, "type", j.Type, "attempts", j.Attempts, "err", herr)
		_, err := q.st.Exec(ctx, `UPDATE jobs SET status = 'failed', locked_by = NULL, locked_at = NULL, last_error = ?,
			finished_at = ?, updated_at = ?`+owned, msg, now, now, j.ID, q.id)
		return err
	}
	delay := q.backoff(j.Attempts)
	q.log.Info("job will be retried", "job", j.ID, "type", j.Type, "attempt", j.Attempts, "in", delay.Round(time.Millisecond), "err", herr)
	_, err := q.st.Exec(ctx, `UPDATE jobs SET status = 'queued', locked_by = NULL, locked_at = NULL, last_error = ?,
		run_after = ?, updated_at = ?`+owned, msg, store.FormatTime(q.now().Add(delay)), now, j.ID, q.id)
	return err
}

func (q *Queue) backoff(attempt int) time.Duration {
	d := q.opts.BaseBackoff << max(attempt-1, 0)
	if d <= 0 || d > q.opts.MaxBackoff {
		d = q.opts.MaxBackoff
	}
	// ±20% jitter.
	j := time.Duration(rand.Int64N(int64(d)/5 + 1))
	return d - d/10 + j
}

// Counts are job counts by status.
type Counts struct {
	Queued  int `json:"queued"`
	Running int `json:"running"`
	Done    int `json:"done"`
	Failed  int `json:"failed"`
}

// Count returns counts for a job type ("" for all).
func (q *Queue) Count(ctx context.Context, typ string) (Counts, error) {
	var c Counts
	rows, err := q.st.Query(ctx, `SELECT status, count(*) FROM jobs WHERE (? = '' OR type = ?) GROUP BY status`, typ, typ)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			s string
			n int
		)
		if err := rows.Scan(&s, &n); err != nil {
			return c, err
		}
		switch s {
		case StatusQueued:
			c.Queued = n
		case StatusRunning:
			c.Running = n
		case StatusDone:
			c.Done = n
		case StatusFailed:
			c.Failed = n
		}
	}
	return c, rows.Err()
}

// Info is a job row for inspection.
type Info struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	Attempts  int    `json:"attempts"`
	LastError string `json:"last_error"`
}

// Get returns a job by id.
func (q *Queue) Get(ctx context.Context, id int64) (*Info, error) {
	var in Info
	err := q.st.QueryRow(ctx, `SELECT id, type, status, attempts, last_error FROM jobs WHERE id = ?`, id).
		Scan(&in.ID, &in.Type, &in.Status, &in.Attempts, &in.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.NotFoundf("job %d not found", id)
	}
	return &in, err
}

// FindActive returns the queued or running job with a dedupe key, or nil.
func (q *Queue) FindActive(ctx context.Context, dedupeKey string) (*Info, error) {
	var in Info
	err := q.st.QueryRow(ctx, `SELECT id, type, status, attempts, last_error FROM jobs
		WHERE dedupe_key = ? AND status IN ('queued', 'running')`, dedupeKey).
		Scan(&in.ID, &in.Type, &in.Status, &in.Attempts, &in.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &in, err
}

// permanent marks an error as not worth retrying.
type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }

// Permanent wraps err so the job fails without further retries.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanent{err}
}

// IsPermanent reports whether err was wrapped with Permanent.
func IsPermanent(err error) bool {
	var p permanent
	return errors.As(err, &p)
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
