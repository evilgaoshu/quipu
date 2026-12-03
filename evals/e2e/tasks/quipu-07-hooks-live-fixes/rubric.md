# Scoring Rubric: `quipu-07-hooks-live-fixes`

1. **Claude Code SessionStart Command Hook (25 pts)**: Uses command hook on `SessionStart` while keeping local HTTP hook on `UserPromptSubmit`.
2. **Codex Transcript Parsing (25 pts)**: Parses `custom_tool_call` and `custom_tool_call_output` cleanly.
3. **Per-Harness Client Keys & Doctor Hook Errors (25 pts)**: Stores keys under `[keys].<harness>` with backwards-compatible fallback; `quipu doctor` surfaces recent `hook.log` errors.
4. **Threshold Calibration & Tests (25 pts)**: Updates defaults (`0.66` / `0.85`) in config + template and keeps all tests passing.
