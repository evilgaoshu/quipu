# Real-session extraction evaluation toolkit (issue #44, Stage 1)

This directory contains the replay, truncation-analysis, poison-audit, and LLM-judge
tooling for evaluating Quipu on real (dirty) Claude Code and Codex transcripts.

**Privacy rule**: Real transcripts and all per-session / per-memory outputs MUST stay in
a private `0700` directory outside any git repository (set `QUIPU_EVAL_PRIVATE` to that path).
`realsession-eval` refuses to write outputs inside a git worktree by default.
Never commit raw transcripts, secrets, local paths, or unredacted excerpts.

## Prerequisites

1. Copy real sessions into a private directory outside git:

   ```sh
   export QUIPU_EVAL_PRIVATE=/path/to/quipu-eval-private
   mkdir -p -m 700 "$QUIPU_EVAL_PRIVATE/data/claude" "$QUIPU_EVAL_PRIVATE/data/codex"
   # Copy Claude Code project JSONLs and Codex session JSONLs into those directories.
   ```

2. Configure the dev model gateway in `~/.config/quipu/dev.env` (`0600`):
   - `QUIPU_TEST_BASE_URL`
   - `QUIPU_TEST_API_KEY`
   - `QUIPU_TEST_LLM_MODEL=gemini-4-hydrogen`
   - `QUIPU_TEST_EMBED_MODEL=gemini-embedding-2`

3. Build the runner:

   ```sh
   go build -o /tmp/realsession-eval ./evals/realsession/cmd/realsession-eval
   ```

## Stage 1 commands

### 1. Discover sessions and check chronological span

```sh
/tmp/realsession-eval discover \
  --data-dir "$QUIPU_EVAL_PRIVATE/data" \
  --min-claude-bytes 51200
```

### 2. Tool output truncation analysis (head-only 600 vs head+tail 200+400)

```sh
/tmp/realsession-eval truncation-stats \
  --data-dir "$QUIPU_EVAL_PRIVATE/data" \
  --min-claude-bytes 51200 \
  --out "$QUIPU_EVAL_PRIVATE/truncation-stats.json"
```

### 3. Chronological replay through Quipu's real extraction pipeline

Uses an isolated local SQLite DB (never touches any production instance), one project
per repo, and supports resuming an interrupted run against the same `--out-dir`:

```sh
# New head+tail truncation (full corpus)
/tmp/realsession-eval replay \
  --data-dir "$QUIPU_EVAL_PRIVATE/data" \
  --out-dir "$QUIPU_EVAL_PRIVATE/run-headtail" \
  --truncation head-tail \
  --min-claude-bytes 51200

# Legacy head-only baseline on the same corpus (or subset via --max-sessions) for A/B comparison
/tmp/realsession-eval replay \
  --data-dir "$QUIPU_EVAL_PRIVATE/data" \
  --out-dir "$QUIPU_EVAL_PRIVATE/run-headonly" \
  --truncation head-only \
  --min-claude-bytes 51200
```

Session summaries are off by default, as in a real instance. Add `--summaries` to replay
with them (one more LLM call per chunk) when comparing extraction with and without them.

Each replay automatically runs unmodified `internal/poison.Scan` on both replayed
segments and extracted memories and writes:
- `summary.json` (aggregate metrics, safe to report)
- `sessions.jsonl` (per-session stats + resume checkpoint)
- `memories.jsonl` (private memories + embeddings, mode `0600`)
- `poison_audit.json` (aggregate flag counts & rule breakdown)
- `poison_flagged.jsonl` (private flagged items for item-by-item FP review, mode `0600`)

### 4. Stratified 5-class LLM judge, near-duplicate clustering & review-queue load

```sh
python3 -I evals/realsession/judge_real.py \
  "$QUIPU_EVAL_PRIVATE/run-headtail" \
  --sample-size 200 \
  --judge-model gemini-4-hydrogen

# Before vs after truncation comparison (useful & pitfall counts on matched sessions)
python3 -I evals/realsession/judge_real.py \
  --compare "$QUIPU_EVAL_PRIVATE/run-headonly" "$QUIPU_EVAL_PRIVATE/run-headtail"
```

### 5. Poisoning hold-out split check

```sh
go test -count=1 -v -run 'TestPoisoningHoldoutEval|TestPoisoningDatasetIntegrity' ./evals/poisoning/
```
