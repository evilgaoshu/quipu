# Task: Implement `quipu backup`, `quipu restore`, and Scheduled Snapshots

## Background
Operators need safe online backups and validated restores for SQLite deployments without stopping the server for backups and without risking corrupted restores against a live database.

## Requirements
1. Implement `quipu backup` (`internal/cli/cmd_backup.go` + `internal/backup/`):
   - Online-safe SQLite snapshot via `VACUUM INTO` (pure Go / `modernc.org/sqlite`, `CGO_ENABLED=0`) written atomically with `0600` permissions.
   - Support `--out <file|dir>`, `--gzip`, `--overwrite`, `--json`, and explicit opt-in `--include-secret-key` (tar/tar.gz bundle with security warning; by default remind operator to back up `secret.key` separately).
2. Implement `quipu restore <file>`:
   - Refuse to run while the server is running (`/healthz` check) or SQLite/WAL is open/locked.
   - Validate SQLite integrity, Quipu schema, and migration checksums; reject snapshots from newer schemas.
   - Save a `0600` pre-restore safety backup (unless `--no-backup`), restore, and run forward-only migrations.
3. Add scheduled snapshots under `[backup]` config (`QUIPU_BACKUP_*`) wired as a background task in `quipu serve` (`a.AddBackground`), retaining the last `keep` snapshots and surfacing status in `quipu doctor`.
4. Keep CLI contract golden snapshots and documentation in sync.
