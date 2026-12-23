package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// JobScheduleLastDue returns the last_due day (YYYY-MM-DD) of a daily job
// schedule, or "" when the schedule has no row yet (table job_schedules).
func (q *Q) JobScheduleLastDue(ctx context.Context, name string) (string, error) {
	var day string
	err := q.db.QueryRowContext(ctx, `SELECT last_due FROM job_schedules WHERE name = ?`, name).Scan(&day)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", mapErr(err, "job schedule")
	}
	return day, nil
}

// SetJobScheduleLastDue creates or updates the row of a daily job schedule.
func (q *Q) SetJobScheduleLastDue(ctx context.Context, name, day string, now time.Time) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO job_schedules (name, last_due, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET last_due = excluded.last_due, updated_at = excluded.updated_at`,
		name, day, ts(now))
	if err != nil {
		return mapErr(err, "job schedule")
	}
	return nil
}
