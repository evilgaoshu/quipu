package app

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/backup"
)

// BackupDeps is owned by the backup/restore work stream (internal/backup).
// Fields are promoted onto App.
type BackupDeps struct {
	// BackupRunner executes scheduled database snapshots while `quipu serve`
	// is running. It is nil when scheduled backups are disabled.
	BackupRunner *backup.Runner
}

// initBackup constructs BackupDeps and registers the scheduled snapshot
// background task when [backup].schedule is enabled. Called by New.
func (a *App) initBackup(_ context.Context) error {
	if !a.Config.Backup.Enabled() {
		return nil
	}
	r, err := backup.NewRunner(a.Store, a.Config, a.Logger)
	if err != nil {
		return err
	}
	a.BackupDeps = BackupDeps{BackupRunner: r}
	a.AddBackground("scheduled-backup", r.Run)
	return nil
}
