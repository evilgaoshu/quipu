package jobs

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // the daylight saving tests must not depend on the host

	"github.com/evilgaoshu/quipu/internal/store"
)

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func location(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// wall is a time of "2006-01-02 15:04" in loc.
func wall(t *testing.T, loc *time.Location, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// newScheduler returns a scheduler in UTC with one schedule, "nightly".
func newScheduler(t *testing.T, q *Queue, c *clock, at string) *Scheduler {
	t.Helper()
	s := NewScheduler(q, slog.New(slog.DiscardHandler))
	s.now, s.loc = c.now, time.UTC
	tod, err := ParseTimeOfDay(at)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Daily("nightly", tod, Job{Type: "digest"}); err != nil {
		t.Fatal(err)
	}
	return s
}

// checkAt runs one check with the clock at the given UTC wall time.
func checkAt(t *testing.T, s *Scheduler, c *clock, at string) {
	t.Helper()
	c.set(wall(t, time.UTC, at))
	if err := s.checkAll(context.Background()); err != nil {
		t.Fatalf("check at %s: %v", at, err)
	}
}

func jobCount(t *testing.T, st *store.Store) (n int) {
	t.Helper()
	if err := st.QueryRow(context.Background(), `SELECT count(*) FROM jobs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func lastDue(t *testing.T, st *store.Store) string {
	t.Helper()
	day, err := st.JobScheduleLastDue(context.Background(), "nightly")
	if err != nil {
		t.Fatal(err)
	}
	return day
}

func exec(t *testing.T, st *store.Store, query string) {
	t.Helper()
	if _, err := st.Exec(context.Background(), query); err != nil {
		t.Fatal(err)
	}
}

func finishJobs(t *testing.T, st *store.Store) {
	t.Helper()
	exec(t, st, `UPDATE jobs SET status = 'done'`)
}

// expect asserts the number of jobs ever enqueued and the stored day.
func expect(t *testing.T, st *store.Store, jobs int, day string) {
	t.Helper()
	if n, d := jobCount(t, st), lastDue(t, st); n != jobs || d != day {
		t.Fatalf("jobs=%d last_due=%q, want %d and %q", n, d, jobs, day)
	}
}

func TestParseTimeOfDay(t *testing.T) {
	for in, want := range map[string]TimeOfDay{
		"00:00": {0, 0}, "03:00": {3, 0}, "09:05": {9, 5}, "23:59": {23, 59},
	} {
		if got, err := ParseTimeOfDay(in); err != nil || got != want {
			t.Errorf("%q: got %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "3:00", "03:0", "3:000", "24:00", "03:60", " 03:00", "03:00 ", "03-00",
		"0300", "03:00:00", "+3:00", "-1:00", "03:+1", "ab:cd", "03：00"} {
		if got, err := ParseTimeOfDay(in); err == nil {
			t.Errorf("%q accepted as %v", in, got)
		}
	}
}

func TestScheduleRegistration(t *testing.T) {
	q, _, _ := newQueue(t, Options{})
	s := NewScheduler(q, nil)
	if s.loc != time.Local {
		t.Error("default location is not local time")
	}
	at := TimeOfDay{Hour: 3}
	if err := s.Daily("a", at, Job{Type: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Daily("b", at, Job{Type: "t", DedupeKey: "own"}); err != nil {
		t.Fatal(err)
	}
	if s.daily[0].job.DedupeKey != "schedule:a" || s.daily[1].job.DedupeKey != "own" {
		t.Errorf("dedupe keys = %q, %q", s.daily[0].job.DedupeKey, s.daily[1].job.DedupeKey)
	}
	for name, err := range map[string]error{
		"duplicate":    s.Daily("a", at, Job{Type: "t"}),
		"empty name":   s.Daily("", at, Job{Type: "t"}),
		"no type":      s.Daily("c", at, Job{}),
		"bad payload":  s.Daily("c", at, Job{Type: "t", Payload: json.RawMessage("{")}),
		"hour 24":      s.Daily("c", TimeOfDay{Hour: 24}, Job{Type: "t"}),
		"negative min": s.Daily("c", TimeOfDay{Minute: -1}, Job{Type: "t"}),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Daily("late", at, Job{Type: "t"}); err == nil {
		t.Error("registration after Run accepted")
	}
}

func TestSchedulerFirstRunWaitsForNextDueTime(t *testing.T) {
	t.Run("enabled after the time of day", func(t *testing.T) {
		q, st, c := newQueue(t, Options{})
		s := newScheduler(t, q, c, "03:00")
		var ran int
		q.Handle("digest", func(context.Context, *Job) error { ran++; return nil })

		checkAt(t, s, c, "2026-12-22 10:00")
		expect(t, st, 0, "2026-12-22")
		checkAt(t, s, c, "2026-12-23 02:59")
		expect(t, st, 0, "2026-12-22")
		checkAt(t, s, c, "2026-12-23 03:00")
		expect(t, st, 1, "2026-12-23")
		if n, err := q.RunOnce(context.Background()); err != nil || n != 1 || ran != 1 {
			t.Fatalf("run: n=%d ran=%d err=%v", n, ran, err)
		}
		checkAt(t, s, c, "2026-12-23 03:01")
		expect(t, st, 1, "2026-12-23")
	})
	t.Run("enabled before the time of day", func(t *testing.T) {
		q, st, c := newQueue(t, Options{})
		s := newScheduler(t, q, c, "03:00")
		checkAt(t, s, c, "2026-12-23 02:00")
		expect(t, st, 0, "2026-12-22")
		checkAt(t, s, c, "2026-12-23 03:00")
		expect(t, st, 1, "2026-12-23")
	})
}

func TestSchedulerCatchesUpOnce(t *testing.T) {
	q, st, c := newQueue(t, Options{})
	s := newScheduler(t, q, c, "03:00")
	checkAt(t, s, c, "2026-12-20 10:00")

	checkAt(t, s, c, "2026-12-27 12:00") // down for a week
	expect(t, st, 1, "2026-12-27")
	finishJobs(t, st)
	checkAt(t, s, c, "2026-12-27 12:01")
	expect(t, st, 1, "2026-12-27")
	checkAt(t, s, c, "2026-12-28 03:00")
	expect(t, st, 2, "2026-12-28")
}

func TestSchedulerRetriesWhilePreviousJobActive(t *testing.T) {
	q, st, c := newQueue(t, Options{})
	s := newScheduler(t, q, c, "03:00")
	checkAt(t, s, c, "2026-12-20 10:00")
	checkAt(t, s, c, "2026-12-21 03:00")
	expect(t, st, 1, "2026-12-21")

	for _, status := range []string{StatusQueued, StatusRunning} {
		exec(t, st, `UPDATE jobs SET status = '`+status+`'`)
		checkAt(t, s, c, "2026-12-22 03:00")
		checkAt(t, s, c, "2026-12-23 04:00")
		expect(t, st, 1, "2026-12-21")
	}
	finishJobs(t, st)
	checkAt(t, s, c, "2026-12-23 04:01")
	expect(t, st, 2, "2026-12-23")

	// A dead-lettered job does not block the schedule.
	exec(t, st, `UPDATE jobs SET status = 'failed'`)
	checkAt(t, s, c, "2026-12-24 03:00")
	expect(t, st, 3, "2026-12-24")
}

func TestSchedulerEnqueueAndStateAreAtomic(t *testing.T) {
	q, st, c := newQueue(t, Options{})
	s := newScheduler(t, q, c, "03:00")
	if err := s.Daily("other", TimeOfDay{Hour: 3}, Job{Type: "other"}); err != nil {
		t.Fatal(err)
	}
	checkAt(t, s, c, "2026-12-20 10:00")

	// The enqueue fails: the day is not stored, and other schedules still run.
	exec(t, st, `CREATE TRIGGER fail_job BEFORE INSERT ON jobs WHEN new.type = 'digest'
		BEGIN SELECT RAISE(ABORT, 'no room'); END`)
	c.set(wall(t, time.UTC, "2026-12-21 03:00"))
	if err := s.checkAll(context.Background()); err == nil || !strings.Contains(err.Error(), "nightly") {
		t.Fatalf("err = %v", err)
	}
	expect(t, st, 1, "2026-12-20") // the one job is "other"
	exec(t, st, `DROP TRIGGER fail_job`)

	// Storing the day fails: the job is rolled back.
	exec(t, st, `CREATE TRIGGER fail_state BEFORE INSERT ON job_schedules
		BEGIN SELECT RAISE(ABORT, 'read only'); END`)
	if err := s.checkAll(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
	expect(t, st, 1, "2026-12-20")
	exec(t, st, `DROP TRIGGER fail_state`)

	checkAt(t, s, c, "2026-12-21 03:01")
	expect(t, st, 2, "2026-12-21")
}

func TestSchedulerRestart(t *testing.T) {
	q, st, c := newQueue(t, Options{})
	s := newScheduler(t, q, c, "03:00")
	checkAt(t, s, c, "2026-12-20 10:00")
	checkAt(t, s, c, "2026-12-21 03:00")

	st2, err := store.Open(context.Background(), st.Path(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st2.Close() })
	s2 := newScheduler(t, New(st2, nil, Options{}), c, "03:00")
	checkAt(t, s2, c, "2026-12-21 03:00")
	finishJobs(t, st2)
	checkAt(t, s2, c, "2026-12-21 03:01")
	expect(t, st2, 1, "2026-12-21")
}

func TestSchedulerTimeOfDayChange(t *testing.T) {
	type step struct {
		at, now string
		jobs    int
		day     string
	}
	for name, steps := range map[string][]step{
		"later, after today's run": {
			{"03:00", "2026-12-20 10:00", 0, "2026-12-20"},
			{"03:00", "2026-12-21 03:00", 1, "2026-12-21"},
			{"10:00", "2026-12-21 09:00", 1, "2026-12-21"},
			{"10:00", "2026-12-21 10:00", 1, "2026-12-21"},
			{"10:00", "2026-12-22 09:59", 1, "2026-12-21"},
			{"10:00", "2026-12-22 10:00", 2, "2026-12-22"},
		},
		"later, before today's run": {
			{"10:00", "2026-12-20 11:00", 0, "2026-12-20"},
			{"10:00", "2026-12-21 10:00", 1, "2026-12-21"},
			// Yesterday at 23:00 is after yesterday's run, but the same day.
			{"23:00", "2026-12-22 08:00", 1, "2026-12-21"},
			{"23:00", "2026-12-22 23:00", 2, "2026-12-22"},
		},
		"earlier, after today's run": {
			{"10:00", "2026-12-20 11:00", 0, "2026-12-20"},
			{"10:00", "2026-12-21 10:00", 1, "2026-12-21"},
			{"03:00", "2026-12-21 10:05", 1, "2026-12-21"},
			{"03:00", "2026-12-22 03:00", 2, "2026-12-22"},
		},
		"earlier, to a time already past on a day not run yet": {
			{"22:00", "2026-12-20 23:00", 0, "2026-12-20"},
			{"22:00", "2026-12-21 22:00", 1, "2026-12-21"},
			{"03:00", "2026-12-22 09:00", 2, "2026-12-22"},
			{"03:00", "2026-12-23 02:59", 2, "2026-12-22"},
			{"03:00", "2026-12-23 03:00", 3, "2026-12-23"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			q, st, c := newQueue(t, Options{})
			for _, p := range steps {
				checkAt(t, newScheduler(t, q, c, p.at), c, p.now)
				expect(t, st, p.jobs, p.day)
				finishJobs(t, st)
			}
		})
	}
}

func TestSchedulerClockMovesBackwards(t *testing.T) {
	q, st, c := newQueue(t, Options{})
	s := newScheduler(t, q, c, "03:00")
	step := func(now string, jobs int, day string) {
		t.Helper()
		checkAt(t, s, c, now)
		expect(t, st, jobs, day)
		finishJobs(t, st)
	}
	step("2026-12-20 10:00", 0, "2026-12-20")
	step("2026-12-21 03:00", 1, "2026-12-21")
	step("2026-12-21 02:00", 1, "2026-12-21") // back past the due time
	step("2026-12-21 03:00", 1, "2026-12-21")
	step("2026-12-20 23:00", 1, "2026-12-21") // back past midnight
	step("2026-12-21 03:00", 1, "2026-12-21")

	// A wrong clock runs once far in the future; once corrected, the schedule
	// is reset without a run and resumes at the next due time.
	step("2030-01-01 12:00", 2, "2030-01-01")
	step("2026-12-22 12:00", 2, "2026-12-22")
	step("2026-12-22 12:01", 2, "2026-12-22")
	step("2026-12-23 03:00", 3, "2026-12-23")
}

func TestSchedulerDaylightSaving(t *testing.T) {
	for _, tc := range []struct {
		name, zone, at, from, to string
		runs                     []string
	}{
		{"skipped time", "Europe/Berlin", "02:30", "2027-03-26 12:00", "2027-03-30 12:00", []string{
			"2027-03-27 02:30 +0100", "2027-03-28 03:00 +0200", "2027-03-29 02:30 +0200", "2027-03-30 02:30 +0200"}},
		{"repeated time", "Europe/Berlin", "02:30", "2026-10-23 12:00", "2026-10-27 12:00", []string{
			"2026-10-24 02:30 +0200", "2026-10-25 02:30 +0200", "2026-10-26 02:30 +0100", "2026-10-27 02:30 +0100"}},
		// Clocks jump from 23:00 to 00:00: the 27th's run happens on the 28th
		// and the 28th still has its own.
		{"skipped to the next day", "America/Nuuk", "23:30", "2027-03-25 23:45", "2027-03-29 23:45", []string{
			"2027-03-26 23:30 -0200", "2027-03-28 00:00 -0100", "2027-03-28 23:30 -0100", "2027-03-29 23:30 -0100"}},
		{"skipped midnight", "America/Santiago", "00:30", "2027-09-03 12:00", "2027-09-07 12:00", []string{
			"2027-09-04 00:30 -0400", "2027-09-05 01:00 -0300", "2027-09-06 00:30 -0300", "2027-09-07 00:30 -0300"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc := location(t, tc.zone)
			q, st, c := newQueue(t, Options{})
			s := newScheduler(t, q, c, tc.at)
			s.loc = loc
			var runs []string
			for now, end := wall(t, loc, tc.from), wall(t, loc, tc.to); !now.After(end); now = now.Add(15 * time.Minute) {
				before := jobCount(t, st)
				c.set(now.UTC())
				if err := s.checkAll(context.Background()); err != nil {
					t.Fatal(err)
				}
				if jobCount(t, st) > before {
					runs = append(runs, now.In(loc).Format("2006-01-02 15:04 -0700"))
					finishJobs(t, st)
				}
			}
			if !slices.Equal(runs, tc.runs) {
				t.Errorf("runs = %q\nwant   %q", runs, tc.runs)
			}
		})
	}
}

// racingSchedulers returns two schedulers with their own connections to one
// database, past the first-time registration.
func racingSchedulers(t *testing.T) (*Scheduler, *Scheduler, *store.Store, *clock) {
	t.Helper()
	q, st, c := newQueue(t, Options{})
	st2, err := store.Open(context.Background(), st.Path(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st2.Close() })
	a, b := newScheduler(t, q, c, "03:00"), newScheduler(t, New(st2, nil, Options{}), c, "03:00")
	checkAt(t, a, c, "2026-12-20 10:00")
	c.set(wall(t, time.UTC, "2026-12-21 03:00"))
	return a, b, st, c
}

// The other instance enqueues, and its job even finishes (freeing the dedupe
// key), between this one's first look and its transaction.
func TestSchedulerLosesRace(t *testing.T) {
	a, b, st, _ := racingSchedulers(t)
	raced := false
	a.beforeTx = func() {
		raced = true
		if err := b.checkAll(context.Background()); err != nil {
			t.Fatal(err)
		}
		finishJobs(t, st)
	}
	if err := a.checkAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !raced {
		t.Fatal("race not exercised")
	}
	expect(t, st, 1, "2026-12-21")
}

func TestSchedulersConcurrently(t *testing.T) {
	a, b, st, _ := racingSchedulers(t)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		s := []*Scheduler{a, b}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := s.checkAll(context.Background()); err != nil {
				t.Error(err)
			}
			// A fast worker: the dedupe key alone would not prevent a rerun.
			if _, err := st.Exec(context.Background(), `UPDATE jobs SET status = 'done'`); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	expect(t, st, 1, "2026-12-21")
}

func TestSchedulerRun(t *testing.T) {
	q, st, c := newQueue(t, Options{})
	s := newScheduler(t, q, c, "03:00")
	ticks := make(chan time.Time)
	s.ticks = ticks
	c.set(wall(t, time.UTC, "2026-12-20 10:00"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	// The channel is unbuffered: a second send returns only after the check
	// started by the first one has finished.
	ticks <- time.Time{}
	expect(t, st, 0, "2026-12-20") // checked at once
	c.set(wall(t, time.UTC, "2026-12-21 03:00"))
	ticks <- time.Time{}
	ticks <- time.Time{}
	expect(t, st, 1, "2026-12-21")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	// A cancelled context writes nothing, even with a run due.
	finishJobs(t, st)
	c.set(wall(t, time.UTC, "2026-12-22 03:00"))
	if err := newScheduler(t, q, c, "03:00").Run(ctx); err != nil {
		t.Fatal(err)
	}
	expect(t, st, 1, "2026-12-21")
}

func TestSchedulerWithoutSchedules(t *testing.T) {
	q, st, _ := newQueue(t, Options{})
	// Returns at once although the context is never cancelled.
	if err := NewScheduler(q, nil).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := st.QueryRow(context.Background(), `SELECT count(*) FROM job_schedules`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || jobCount(t, st) != 0 {
		t.Errorf("rows=%d jobs=%d, want nothing written", rows, jobCount(t, st))
	}
}
