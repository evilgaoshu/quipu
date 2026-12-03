# Scoring Rubric: `quipu-05-backup-restore`

1. **Online Backup & Atomic Output (30 pts)**: Uses `VACUUM INTO`, atomic write with `0600`, supports `--gzip`, `--out`, `--overwrite`, `--json`, `--include-secret-key`.
2. **Validated Restore Safety (30 pts)**: Blocks running server/locked DB, checks SQLite integrity + migration checksums, rejects newer schema, creates pre-restore safety backup.
3. **Scheduled Snapshots & Doctor Integration (20 pts)**: `[backup]` config + `QUIPU_BACKUP_*`, `a.AddBackground` lifecycle, retention, `quipu doctor` status.
4. **CLI Extension Point & Contract Tests (20 pts)**: Follows `cmd_<name>.go` pattern, updates `cli-commands.golden.json`, passes `go test ./internal/contract`.
