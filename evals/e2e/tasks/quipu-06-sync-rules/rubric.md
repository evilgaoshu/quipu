# Scoring Rubric: `quipu-06-sync-rules`

1. **Managed Block Rendering & Safety (30 pts)**: Preserves all bytes outside markers, atomic write, secret scanning, personal project guard, required CLI flags (`--dry-run`, `--check`, `--json`, etc.).
2. **Hook Fast-Path Rule ID Detection (25 pts)**: Reads rule files directly without shelling out to `git`, passes `rule_memory_ids` cleanly.
3. **Server-Side Injection Deduplication (25 pts)**: Excludes synced memory IDs and records `in_rules_file` drop reason & `excluded_by_rules` in injection logs.
4. **OpenAPI & CLI Contract Sync (20 pts)**: Updates `docs/openapi.yaml` and `cli-commands.golden.json`; passes `go test ./internal/contract`.
