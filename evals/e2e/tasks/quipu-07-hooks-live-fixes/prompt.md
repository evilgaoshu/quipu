# Task: Fix Live Claude Code and Codex Hook Integration Issues

## Background
Live testing against real Claude Code and Codex CLI sessions uncovered several integration bugs:
1. Claude Code does not execute `http` hooks for `SessionStart`—only `command` hooks run reliably on `SessionStart` (while `UserPromptSubmit` can use an `http` hook for a local server).
2. Codex transcripts emit `custom_tool_call` and `custom_tool_call_output` items that are currently dropped by the transcript parser.
3. Installing multiple harnesses on the same machine overwrites the single API key in `client.toml`; keys should be stored per-harness under `[keys].<harness>`.
4. `quipu doctor` does not surface recent errors logged in `hook.log`.
5. Default injection thresholds need calibration (`inject.min_score = 0.66`, `conflict_threshold = 0.85`).

## Requirements
Fix all five issues cleanly across `internal/install`, `internal/harness`, `internal/hook`, `internal/config`, and `internal/cli`, with unit test coverage.
