// Package jobs is the background job queue backed by the jobs table
// (migration 0006) and an in-process worker.
//
// Owned by the retrieval milestone (M2). Intended shape:
//
//   - Enqueue(ctx, q *store.Q, Job) inside the transaction of the change that
//     needs it (outbox), e.g. from a service.MemoryHook;
//   - a Worker registered with app.RegisterBackground that claims ready jobs
//     (status='queued' AND run_after <= now), runs the Handler registered for
//     the job type, and retries with backoff up to max_attempts.
//
// This interface is a starting point and may be changed by that milestone.
package jobs

import (
	"context"
	"encoding/json"
	"time"
)

// Job is a unit of background work.
type Job struct {
	Type      string
	Payload   json.RawMessage
	DedupeKey string
	RunAfter  time.Time
	Priority  int
}

// Handler executes jobs of one type.
type Handler func(ctx context.Context, payload json.RawMessage) error

// Queue enqueues jobs.
type Queue interface {
	Enqueue(ctx context.Context, j Job) error
}
