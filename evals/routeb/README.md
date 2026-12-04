# Route B Prototype Evaluation Toolkit

Offline evaluation harness for validating Route B: turning real coding sessions
into daily `CLAUDE.md` / `AGENTS.md` pull-request diffs for line-by-line author
adjudication, without modifying `internal/` or CLI product code.

## Privacy Rule

All raw transcripts, isolated SQLite databases, per-day diffs, and adjudication
sheets MUST live in a private `0700` directory outside any git repository
(e.g. `$QUIPU_EVAL_PRIVATE/route-b/`). Both `routeb-eval` and `adjudicate.py`
refuse to write outputs inside a git worktree by default.

## Workflow

1. **Build `routeb-eval`** (on remote build host `de`):

   ```sh
   go build -o /tmp/routeb-eval ./evals/routeb/cmd/routeb-eval
   ```

2. **Replay sessions chronologically by UTC+8 calendar day and dry-run `rulesync`**:

   ```sh
   /tmp/routeb-eval \
     --data-dir "$QUIPU_EVAL_PRIVATE/data/antigravity" \
     --repo-dir /path/to/quipu \
     --out-dir "$QUIPU_EVAL_PRIVATE/route-b" \
     --project quipu \
     --provider openai \
     --llm-model deepseek-v4.1-flash
   ```

   Outputs (`0600` inside `0700` dir):
   - `sessions.jsonl` — per-session extraction checkpoint (resumable)
   - `daily_snapshots.json` — end-of-day `rulesync` block, unified diff, and stats
   - `daily_changes.jsonl` — every added/modified rule line with provenance & `CLAUDE.md` overlap
   - `summary.json` — privacy-safe aggregate metrics

3. **Generate offline HTML + CSV adjudication sheets**:

   ```sh
   python3 -I evals/routeb/adjudicate.py "$QUIPU_EVAL_PRIVATE/route-b"
   ```

   Writes `adjudication.html` (`0600`), `adjudication.csv` (`0600`), and
   `sampling_manifest.json` (`0600`).

4. **Score completed author adjudication**:

   ```sh
   python3 -I evals/routeb/score.py \
     "$QUIPU_EVAL_PRIVATE/route-b/adjudication_filled.csv" \
     --summary "$QUIPU_EVAL_PRIVATE/route-b/summary.json" \
     --json-out "$QUIPU_EVAL_PRIVATE/route-b/score_metrics.json"
   ```

## Tests

```sh
# Go tests (run on de)
go test -v ./evals/routeb/...

# Python tests
python3 -I -m unittest discover -s evals/routeb -p 'test_*.py'
```
