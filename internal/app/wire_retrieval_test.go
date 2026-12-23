package app

import (
	"context"
	"log/slog"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/jobs"
)

// The scheduler is wired with nothing to do: starting the background tasks
// leaves no schedule state and no scheduled job, and schedules can still be
// added before the start.
func TestSchedulerWiring(t *testing.T) {
	cfg, err := config.Load(config.Options{Home: t.TempDir(), Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, err := New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	var found bool
	for _, task := range a.background {
		found = found || task.name == "job-schedules"
	}
	if !found {
		t.Fatal("scheduler is not registered as a background task")
	}
	// Returns at once with no schedule, without a cancel.
	if err := a.Schedules.Run(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := a.Store.QueryRow(ctx, `SELECT (SELECT count(*) FROM job_schedules) + (SELECT count(*) FROM jobs)`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("%d rows written with no schedule registered", rows)
	}

	b, err := New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Schedules.Daily("test", jobs.TimeOfDay{Hour: 3}, jobs.Job{Type: "test"}); err != nil {
		t.Fatalf("register before start: %v", err)
	}
}
