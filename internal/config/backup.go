package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BackupConfig configures automatic scheduled database snapshots (run by
// `quipu serve`) and the default directory used by `quipu backup`.
type BackupConfig struct {
	// Schedule controls automatic snapshots during `quipu serve`.
	// Empty, "off" or "none" disables scheduled snapshots. Accepted active
	// values: "daily" (03:00 UTC), "hourly", a daily UTC clock time "HH:MM"
	// (24-hour, e.g. "02:30"), or a Go duration >= 1m (e.g. "24h", "12h").
	Schedule string `toml:"schedule" env:"QUIPU_BACKUP_SCHEDULE"`
	// Dir is where scheduled snapshots (and `quipu backup` without --out)
	// are written. Relative paths are resolved against Home.
	Dir string `toml:"dir" env:"QUIPU_BACKUP_DIR"`
	// Keep is how many scheduled snapshots are retained after each
	// successful run. 0 keeps all snapshots.
	Keep int `toml:"keep" env:"QUIPU_BACKUP_KEEP"`
	// Compress gzip-compresses scheduled snapshots (.db.gz).
	Compress bool `toml:"compress" env:"QUIPU_BACKUP_COMPRESS"`
}

func defaultBackup() BackupConfig {
	return BackupConfig{
		Schedule: "",
		Dir:      "backups",
		Keep:     7,
		Compress: true,
	}
}

func (b *BackupConfig) normalize() {
	b.Schedule = strings.ToLower(strings.TrimSpace(b.Schedule))
	b.Dir = strings.TrimSpace(b.Dir)
}

// Enabled reports whether scheduled backups are enabled.
func (b BackupConfig) Enabled() bool {
	s := strings.ToLower(strings.TrimSpace(b.Schedule))
	return s != "" && s != "off" && s != "none"
}

func (b BackupConfig) validate() error {
	var errs []error
	if b.Enabled() {
		if _, err := NextBackupTime(b.Schedule, time.Now().UTC()); err != nil {
			errs = append(errs, fmt.Errorf("backup.schedule %q: %w", b.Schedule, err))
		}
	}
	if b.Keep < 0 {
		errs = append(errs, errors.New("backup.keep must be >= 0"))
	}
	return errors.Join(errs...)
}

// NextBackupTime returns the next UTC time strictly after `after` for a
// backup schedule specification ("daily", "hourly", "HH:MM", or a Go duration
// >= 1m).
func NextBackupTime(schedule string, after time.Time) (time.Time, error) {
	s := strings.ToLower(strings.TrimSpace(schedule))
	now := after.UTC()
	switch s {
	case "", "off", "none":
		return time.Time{}, errors.New("schedule is disabled")
	case "daily":
		return nextDailyUTC(now, 3, 0), nil
	case "hourly":
		return now.Truncate(time.Hour).Add(time.Hour), nil
	}
	if hh, mm, ok := parseClockUTC(s); ok {
		return nextDailyUTC(now, hh, mm), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return time.Time{}, errors.New(`want "daily", "hourly", "HH:MM" (UTC), a duration >= 1m, or "off"`)
	}
	if d < time.Minute {
		return time.Time{}, errors.New("duration must be at least 1m")
	}
	return now.Add(d), nil
}

func parseClockUTC(s string) (hh, mm int, ok bool) {
	s = strings.TrimSuffix(s, "z")
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func nextDailyUTC(after time.Time, hh, mm int) time.Time {
	cand := time.Date(after.Year(), after.Month(), after.Day(), hh, mm, 0, 0, time.UTC)
	if !cand.After(after) {
		cand = time.Date(after.Year(), after.Month(), after.Day()+1, hh, mm, 0, 0, time.UTC)
	}
	return cand
}
