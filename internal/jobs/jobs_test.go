package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newQueue(t *testing.T, opts Options) (*Queue, *store.Store, *clock) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "q.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	q := New(st, slog.New(slog.DiscardHandler), opts)
	c := &clock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	q.now = c.now
	return q, st, c
}

func status(t *testing.T, st *store.Store, id int64) (s string, attempts int, lastErr string) {
	t.Helper()
	if err := st.QueryRow(context.Background(), `SELECT status, attempts, last_error FROM jobs WHERE id = ?`, id).Scan(&s, &attempts, &lastErr); err != nil {
		t.Fatal(err)
	}
	return
}

func TestEnqueueDedupeAndOutbox(t *testing.T) {
	q, st, _ := newQueue(t, Options{})
	ctx := context.Background()
	ok, err := q.Enqueue(ctx, nil, Job{Type: "t", DedupeKey: "k"})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, _ := q.Enqueue(ctx, nil, Job{Type: "t", DedupeKey: "k"}); ok {
		t.Error("duplicate dedupe key inserted")
	}
	if ok, _ := q.Enqueue(ctx, nil, Job{Type: "t"}); !ok {
		t.Error("job without key not inserted")
	}
	if _, err := q.Enqueue(ctx, nil, Job{Type: "t", Payload: json.RawMessage("{bad")}); err == nil {
		t.Error("invalid payload accepted")
	}
	// A rolled-back transaction leaves no job behind.
	_ = st.InTx(ctx, func(tx *store.Q) error {
		if _, err := q.Enqueue(ctx, tx, Job{Type: "t", DedupeKey: "tx"}); err != nil {
			t.Fatal(err)
		}
		return errors.New("rollback")
	})
	var n int
	_ = st.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&n)
	if n != 2 {
		t.Errorf("jobs = %d", n)
	}
	// Once done, the dedupe key is free again.
	q.Handle("t", func(context.Context, *Job) error { return nil })
	for {
		if n, err := q.RunOnce(ctx); err != nil || n == 0 {
			break
		}
	}
	if ok, _ := q.Enqueue(ctx, nil, Job{Type: "t", DedupeKey: "k"}); !ok {
		t.Error("dedupe key not released after completion")
	}
}

func TestRetryBackoffAndDeadLetter(t *testing.T) {
	q, st, c := newQueue(t, Options{MaxAttempts: 3, BaseBackoff: time.Second, MaxBackoff: time.Minute})
	ctx := context.Background()
	var calls atomic.Int32
	q.Handle("flaky", func(_ context.Context, j *Job) error {
		calls.Add(1)
		if int(calls.Load()) != j.Attempts {
			t.Errorf("attempt %d, call %d", j.Attempts, calls.Load())
		}
		return errors.New("boom")
	})
	_, _ = q.Enqueue(ctx, nil, Job{Type: "flaky"})
	var id int64
	_ = st.QueryRow(ctx, `SELECT id FROM jobs`).Scan(&id)

	if n, _ := q.RunOnce(ctx); n != 1 {
		t.Fatal("not claimed")
	}
	if s, a, e := status(t, st, id); s != StatusQueued || a != 1 || e != "boom" {
		t.Errorf("after 1st failure: %s %d %q", s, a, e)
	}
	// Not ready until the backoff elapses.
	if n, _ := q.RunOnce(ctx); n != 0 {
		t.Error("claimed before backoff")
	}
	c.advance(1200 * time.Millisecond)
	if n, _ := q.RunOnce(ctx); n != 1 {
		t.Error("not claimed after backoff")
	}
	c.advance(2400 * time.Millisecond) // second backoff ~2s
	if n, _ := q.RunOnce(ctx); n != 1 {
		t.Error("third attempt not claimed")
	}
	if s, a, _ := status(t, st, id); s != StatusFailed || a != 3 {
		t.Errorf("dead letter: %s %d", s, a)
	}
	c.advance(time.Hour)
	if n, _ := q.RunOnce(ctx); n != 0 {
		t.Error("failed job claimed again")
	}
	cnt, _ := q.Count(ctx, "flaky")
	if cnt.Failed != 1 {
		t.Errorf("counts = %+v", cnt)
	}

	// Permanent errors fail at once; panics are errors.
	q.Handle("perm", func(context.Context, *Job) error { return Permanent(errors.New("bad input")) })
	q.Handle("panic", func(context.Context, *Job) error { panic("oops") })
	_, _ = q.Enqueue(ctx, nil, Job{Type: "perm"})
	_, _ = q.Enqueue(ctx, nil, Job{Type: "panic", MaxAttempts: 1})
	q.RunOnce(ctx)
	q.RunOnce(ctx)
	rows, _ := st.Query(ctx, `SELECT type, status, last_error FROM jobs WHERE type IN ('perm', 'panic')`)
	defer rows.Close()
	for rows.Next() {
		var typ, s, e string
		_ = rows.Scan(&typ, &s, &e)
		if s != StatusFailed || e == "" {
			t.Errorf("%s: %s %q", typ, s, e)
		}
	}
}

func TestPriorityAndBatch(t *testing.T) {
	q, _, _ := newQueue(t, Options{})
	ctx := context.Background()
	var order []string
	var batchSizes []int
	q.Handle("single", func(_ context.Context, j *Job) error {
		order = append(order, "single")
		return nil
	})
	q.HandleBatch("batch", 3, func(_ context.Context, js []*Job) ([]error, error) {
		batchSizes = append(batchSizes, len(js))
		order = append(order, "batch")
		errs := make([]error, len(js))
		errs[0] = Permanent(errors.New("first fails"))
		return errs, nil
	})
	_, _ = q.Enqueue(ctx, nil, Job{Type: "single", Priority: 0})
	for i := 0; i < 5; i++ {
		_, _ = q.Enqueue(ctx, nil, Job{Type: "batch", Priority: 10})
	}
	for {
		n, err := q.RunOnce(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	if len(order) != 3 || order[0] != "batch" || order[1] != "batch" || order[2] != "single" {
		t.Errorf("order = %v", order)
	}
	if len(batchSizes) != 2 || batchSizes[0] != 3 || batchSizes[1] != 2 {
		t.Errorf("batch sizes = %v", batchSizes)
	}
	c, _ := q.Count(ctx, "batch")
	if c.Done != 3 || c.Failed != 2 {
		t.Errorf("batch counts = %+v", c)
	}
}

func TestLeaseExpiryAndShutdown(t *testing.T) {
	q, st, c := newQueue(t, Options{VisibilityTimeout: time.Minute, MaxAttempts: 2})
	ctx := context.Background()
	_, _ = q.Enqueue(ctx, nil, Job{Type: "t"})
	var id int64
	_ = st.QueryRow(ctx, `SELECT id FROM jobs`).Scan(&id)
	// Simulate a crashed worker holding the lease.
	if _, err := st.Exec(ctx, `UPDATE jobs SET status = 'running', attempts = 1, locked_by = 'dead', locked_at = ?`,
		store.FormatTime(c.now())); err != nil {
		t.Fatal(err)
	}
	ran := make(chan struct{}, 4)
	q.Handle("t", func(ctx context.Context, j *Job) error {
		ran <- struct{}{}
		<-ctx.Done() // runs until shutdown
		return ctx.Err()
	})
	if n, _ := q.RunOnce(ctx); n != 0 {
		t.Fatal("claimed a job with a live lease")
	}
	c.advance(2 * time.Minute)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.RunOnce(runCtx)
	}()
	<-ran
	cancel()
	<-done
	// Shutdown releases the job without consuming the attempt.
	if s, a, _ := status(t, st, id); s != StatusQueued || a != 1 {
		t.Errorf("after shutdown: %s %d", s, a)
	}

	// A lease that expires on the last attempt dead-letters the job.
	if _, err := st.Exec(ctx, `UPDATE jobs SET status = 'running', attempts = 2, locked_by = 'dead', locked_at = ?`,
		store.FormatTime(c.now())); err != nil {
		t.Fatal(err)
	}
	c.advance(2 * time.Minute)
	if n, _ := q.RunOnce(ctx); n != 0 {
		t.Error("exhausted job claimed")
	}
	if s, _, e := status(t, st, id); s != StatusFailed || e == "" {
		t.Errorf("expired last attempt: %s %q", s, e)
	}
}

func TestRunLoop(t *testing.T) {
	q, _, _ := newQueue(t, Options{Workers: 3, PollInterval: 10 * time.Millisecond})
	q.now = func() time.Time { return time.Now().UTC() }
	ctx, cancel := context.WithCancel(context.Background())
	var n atomic.Int32
	q.Handle("t", func(context.Context, *Job) error { n.Add(1); return nil })
	stopped := make(chan struct{})
	go func() { q.Run(ctx); close(stopped) }()
	for i := 0; i < 20; i++ {
		_, _ = q.Enqueue(context.Background(), nil, Job{Type: "t"})
		q.Notify()
	}
	deadline := time.Now().Add(5 * time.Second)
	for n.Load() < 20 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-stopped
	if n.Load() != 20 {
		t.Errorf("ran %d jobs", n.Load())
	}
}
