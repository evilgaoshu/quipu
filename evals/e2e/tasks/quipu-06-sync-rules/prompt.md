# Task: Add `quipu sync rules` Export and Hook Rule-File Deduplication

## Background
Teams want confirmed project memories synced into repository rule files (`CLAUDE.md` / `AGENTS.md`) inside a managed marker block, without duplicating those same memories during dynamic hook injection.

## Requirements
1. Implement `quipu sync rules` (`internal/cli/cmd_sync.go` + `internal/rulesync/`):
   - Renders confirmed memories into a clearly delimited managed block inside the target rule file while preserving every byte outside the block.
   - Excludes personal projects by default (require `--allow-personal`), scans exported text with `internal/secrets`, and supports `--dir`, `--file`, `--include`, `--project`, `--allow-personal`, `--dry-run`, `--check`, and `--json`.
   - Embeds stable `quipu:id` tags so hooks can detect synced memories.
2. Implement hook-side deduplication:
   - Have `quipu hook` read `quipu:id` tags directly from repo rule-file managed blocks (direct file reads only—do NOT spawn `git` subprocesses in the hook hot path) and pass `quipu.rule_memory_ids` to the server.
   - In `internal/inject`, skip injecting memories already present in the rule file and record the exclusion (`excluded_by_rules` and `dropped[].reason = "in_rules_file"`).
3. Update `docs/openapi.yaml`, CLI contract golden, and docs.
