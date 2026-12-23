-- State of the daily job schedules (internal/jobs/schedule.go), one row per
-- schedule name. Depends on no other table.

CREATE TABLE job_schedules (
    name       TEXT NOT NULL PRIMARY KEY CHECK (name <> ''),
    -- Calendar day (YYYY-MM-DD, server local time) of the latest due time that
    -- has been handled: its job was enqueued, or the day was recorded as the
    -- starting point without one. It is a day, not an instant: the time of day
    -- belongs to the registration, so changing it cannot run a day twice.
    last_due   TEXT NOT NULL CHECK (last_due GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
    updated_at TEXT NOT NULL -- UTC, like other timestamps
);
