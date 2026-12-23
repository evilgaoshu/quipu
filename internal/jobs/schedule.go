package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/store"
)

// Daily schedules enqueue a job every day at a time of day, in the server's
// local time. The state is one calendar day per schedule name (table
// job_schedules, migration 0190).
//
//   - The day that is due is today once the local wall clock reads the time of
//     day or later, otherwise yesterday. When it is after the stored day, the
//     job is enqueued and the day stored in one transaction. If nothing was
//     enqueued (an error, or the previous job with the same DedupeKey is still
//     queued or running), the stored day is kept and the next check retries.
//   - Missing several days (server down) leads to one catch-up run.
//   - The first time a name is seen, the due day is stored without enqueuing:
//     enabling a 03:00 schedule at 10:00 does not run at once; the first run
//     is at the next due time.
//   - A day runs at most once, whatever the clock does within it. A time of day
//     skipped by daylight saving runs as soon as the clock jumps past it; a
//     repeated one runs the first time only. Changing the time of day never
//     reruns a day; moving it earlier, to a time already past today, runs
//     today's job at the next check if it has not run yet.
//   - A clock stepped back reruns nothing while the stored day is at most one
//     day ahead of the due day. Further ahead, it was written by a wrong
//     clock: it is reset to the due day, without enqueuing, so the schedule
//     does not stay silent until the clock catches up.
//
// Retries of the enqueued job are left to the queue.

const scheduleInterval = time.Minute

// TimeOfDay is a wall clock time with minute precision.
type TimeOfDay struct {
	Hour, Minute int
}

// ParseTimeOfDay parses "HH:MM" strictly: two digits, a colon and two digits,
// from 00:00 to 23:59.
func ParseTimeOfDay(s string) (TimeOfDay, error) {
	t, err := time.Parse("15:04", s)
	// time.Parse also accepts a one-digit hour; the length check does not.
	if err != nil || len(s) != len("15:04") {
		return TimeOfDay{}, fmt.Errorf("jobs: time of day %q: want HH:MM from 00:00 to 23:59", s)
	}
	return TimeOfDay{Hour: t.Hour(), Minute: t.Minute()}, nil
}

type dailySchedule struct {
	name string
	at   TimeOfDay
	job  Job
}

// Scheduler enqueues the jobs of the registered daily schedules.
type Scheduler struct {
	q   *Queue
	log *slog.Logger

	// Replaced by tests.
	now      func() time.Time
	loc      *time.Location
	ticks    <-chan time.Time // nil: every scheduleInterval
	beforeTx func()

	mu      sync.Mutex
	daily   []dailySchedule
	started bool
}

// NewScheduler returns a scheduler enqueuing into q, using local time.
func NewScheduler(q *Queue, log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.Default()
	}
	return &Scheduler{q: q, log: log.With("component", "scheduler"), now: time.Now, loc: time.Local}
}

// Daily registers job to be enqueued every day at the given time. name
// identifies the persisted state, so it must stay stable across releases. An
// empty job.DedupeKey becomes "schedule:<name>". It must be called before Run.
func (s *Scheduler) Daily(name string, at TimeOfDay, job Job) error {
	switch {
	case name == "":
		return errors.New("jobs: schedule name is required")
	case at.Hour < 0 || at.Hour > 23 || at.Minute < 0 || at.Minute > 59:
		return fmt.Errorf("jobs: schedule %s: invalid time of day %d:%d", name, at.Hour, at.Minute)
	case job.Type == "":
		return fmt.Errorf("jobs: schedule %s: job type is required", name)
	case len(job.Payload) > 0 && !json.Valid(job.Payload):
		return fmt.Errorf("jobs: schedule %s: payload is not valid JSON", name)
	}
	if job.DedupeKey == "" {
		job.DedupeKey = "schedule:" + name
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return fmt.Errorf("jobs: schedule %s: registered after the scheduler started", name)
	}
	for _, d := range s.daily {
		if d.name == name {
			return fmt.Errorf("jobs: schedule %s: already registered", name)
		}
	}
	s.daily = append(s.daily, dailySchedule{name: name, at: at, job: job})
	return nil
}

// Run checks the schedules at once and then every minute until ctx is
// cancelled. With no schedule registered it returns immediately. Register it
// with app.AddBackground.
func (s *Scheduler) Run(ctx context.Context) error {
	s.mu.Lock()
	s.started = true
	idle := len(s.daily) == 0
	s.mu.Unlock()
	if idle {
		return nil
	}
	ticks := s.ticks
	if ticks == nil {
		t := time.NewTicker(scheduleInterval)
		defer t.Stop()
		ticks = t.C
	}
	for {
		if err := s.checkAll(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("check schedules", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
		}
	}
}

// checkAll checks every schedule; one failing does not stop the others.
func (s *Scheduler) checkAll(ctx context.Context) error {
	s.mu.Lock()
	daily := s.daily
	s.mu.Unlock()
	var errs []error
	for _, d := range daily {
		if err := s.check(ctx, d); err != nil {
			errs = append(errs, fmt.Errorf("jobs: schedule %s: %w", d.name, err))
		}
	}
	return errors.Join(errs...)
}

type scheduleAction int

const (
	scheduleKeep   scheduleAction = iota // nothing to do
	scheduleRecord                       // store the due day without a job
	scheduleRun                          // enqueue and store the due day
)

// scheduleStep compares the stored day ("" if none) with the due day. Both are
// YYYY-MM-DD, so they order as strings.
func scheduleStep(last string, due time.Time) scheduleAction {
	day := due.Format(time.DateOnly)
	switch {
	case last == "":
		return scheduleRecord
	case day > last:
		return scheduleRun
	case last > due.AddDate(0, 0, 1).Format(time.DateOnly):
		return scheduleRecord
	}
	return scheduleKeep
}

// dueDay is the calendar day (as midnight UTC, free of daylight saving) whose
// run is the latest one due at local. Comparing wall clock readings, rather
// than building the due instant, needs no rule for times that do not exist or
// occur twice.
func dueDay(local time.Time, at TimeOfDay) time.Time {
	y, m, d := local.Date()
	if local.Hour()*60+local.Minute() < at.Hour*60+at.Minute {
		d--
	}
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (s *Scheduler) check(ctx context.Context, d dailySchedule) error {
	now := s.now()
	due := dueDay(now.In(s.loc), d.at)
	// Look first without the write lock: almost every check has nothing to do.
	last, err := s.q.st.JobScheduleLastDue(ctx, d.name)
	if err != nil || scheduleStep(last, due) == scheduleKeep {
		return err
	}
	if s.beforeTx != nil {
		s.beforeTx()
	}
	var (
		step   scheduleAction
		queued bool
	)
	err = s.q.st.InTx(ctx, func(tx *store.Q) error {
		// Read again under the write lock: another instance may have won.
		var err error
		if last, err = tx.JobScheduleLastDue(ctx, d.name); err != nil {
			return err
		}
		switch step = scheduleStep(last, due); step {
		case scheduleKeep:
			return nil
		case scheduleRun:
			if queued, err = s.q.Enqueue(ctx, tx, d.job); err != nil || !queued {
				return err
			}
		}
		return tx.SetJobScheduleLastDue(ctx, d.name, due.Format(time.DateOnly), now)
	})
	if err != nil {
		return err
	}
	switch {
	case queued:
		s.q.Notify()
		s.log.Info("scheduled job enqueued", "schedule", d.name, "type", d.job.Type, "day", due.Format(time.DateOnly))
	case step == scheduleRun:
		s.log.Debug("previous scheduled job still queued or running", "schedule", d.name, "type", d.job.Type)
	case step == scheduleRecord && last != "":
		s.log.Warn("schedule was ahead of the clock, reset", "schedule", d.name, "stored", last, "now", due.Format(time.DateOnly))
	}
	return nil
}
