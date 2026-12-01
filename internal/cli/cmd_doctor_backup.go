package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/evilgaoshu/quipu/internal/backup"
	"github.com/evilgaoshu/quipu/internal/config"
)

// checkBackup reports scheduled backup configuration, backup directory
// permissions, and the outcome of the most recent backup recorded in
// <home>/backup-status.json.
func checkBackup(_ context.Context, cfg *config.Config, d *doctor) {
	dir := cfg.BackupDir()
	if st, err := os.Stat(dir); err == nil && st.Mode().Perm()&0o077 != 0 {
		d.report(levelWarn, "backup", "%s is accessible by other users (mode %v); run chmod 700", dir, st.Mode().Perm())
	}
	statusPath := backup.StatusPath(cfg.Home)
	if st, err := os.Stat(statusPath); err == nil && st.Mode().Perm()&0o077 != 0 {
		d.report(levelWarn, "backup", "%s is readable by other users (mode %v); run chmod 600", statusPath, st.Mode().Perm())
	}

	schedDesc := ""
	if cfg.Backup.Enabled() {
		keepDesc := fmt.Sprintf("keep=%d", cfg.Backup.Keep)
		if cfg.Backup.Keep == 0 {
			keepDesc = "keep=all"
		}
		schedDesc = fmt.Sprintf("schedule=%s, dir=%s, %s, compress=%t",
			cfg.Backup.Schedule, dir, keepDesc, cfg.Backup.Compress)
		if next, err := config.NextBackupTime(cfg.Backup.Schedule, time.Now().UTC()); err == nil {
			schedDesc += fmt.Sprintf(", next=%s", next.Format(time.RFC3339))
		}
	}

	st, err := backup.ReadStatus(cfg.Home)
	if err != nil {
		d.report(levelWarn, "backup", "cannot read backup status (%s): %v", statusPath, err)
		return
	}
	if st == nil {
		if cfg.Backup.Enabled() {
			d.report(levelInfo, "backup", "scheduled backups enabled (%s); no backups recorded yet", schedDesc)
		} else {
			d.report(levelInfo, "backup", "scheduled backups disabled (set [backup].schedule in config.toml to enable); run `quipu backup` for manual snapshots")
		}
		return
	}

	if cfg.Backup.Enabled() {
		d.report(levelInfo, "backup", "scheduled: %s", schedDesc)
	}

	source := st.LastSource
	if source == "" {
		source = "backup"
	}

	if st.LastOK {
		when := "unknown time"
		if st.LastSuccessAt != nil {
			when = st.LastSuccessAt.UTC().Format(time.RFC3339)
		} else if st.LastAttemptAt != nil {
			when = st.LastAttemptAt.UTC().Format(time.RFC3339)
		}
		extra := ""
		if st.RetainedCount > 0 {
			extra = fmt.Sprintf(", %d scheduled retained", st.RetainedCount)
		}
		d.report(levelOK, "backup", "last %s backup succeeded at %s (%s, %s%s)",
			source, when, st.LastSuccessPath, formatBytes(st.LastSizeBytes), extra)
		return
	}

	failWhen := "unknown time"
	if st.LastErrorAt != nil {
		failWhen = st.LastErrorAt.UTC().Format(time.RFC3339)
	} else if st.LastAttemptAt != nil {
		failWhen = st.LastAttemptAt.UTC().Format(time.RFC3339)
	}
	d.report(levelWarn, "backup", "last %s backup failed at %s: %s", source, failWhen, st.LastError)
	if st.LastSuccessAt != nil {
		d.report(levelInfo, "backup", "last successful backup at %s (%s, %s)",
			st.LastSuccessAt.UTC().Format(time.RFC3339), st.LastSuccessPath, formatBytes(st.LastSizeBytes))
	}
}
