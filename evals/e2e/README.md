# End-to-End Blind Evaluation Suite (Issue #44, Stage 2)

Evaluates whether **Quipu automatic extraction + dynamic `auto`-mode recall** beats, matches, or complements hand-written `CLAUDE.md` / `AGENTS.md` on real multi-file engineering tasks—and measures how often injected memories mislead the agent.

## Task Set (`index.json`)

18 real multi-file commits across 4 repositories:

| Repository | Visibility | Tasks | Arms | Storage |
| --- | --- | ---: | --- | --- |
| `quipu` | Public | 8 (2 pilot) | `none`, `claude_md`, `quipu`, `claude_md_quipu` | `evals/e2e/tasks/<id>/` (in repo) |
| `xfusionai` | Private | 4 | `none`, `claude_md`, `quipu`, `claude_md_quipu` | `$QUIPU_EVAL_PRIVATE/e2e/tasks/<id>/` (0700, out of repo) |
| `zhiye-page` | Private | 4 | `none`, `claude_md`, `quipu`, `claude_md_quipu` | `$QUIPU_EVAL_PRIVATE/e2e/tasks/<id>/` (0700, out of repo) |
| `new-api` | Private | 2 | `none`, `quipu` | `$QUIPU_EVAL_PRIVATE/e2e/tasks/<id>/` (0700, out of repo) |

Each task directory contains:
- `meta.json` — `base_commit` (parent), `target_commit`, `cutoff` (commit timestamp), `arms`, `test_cmd`, `hidden_test_files`, `conventions_tested`.
- `prompt.md` — realistic engineering specification without leaking implementation internals.
- `hidden_tests.patch` — tests introduced/modified in `target_commit`, applied **only** at grading time after the agent finishes.
- `rubric.md` — 0–100 scoring rubric grounded in the real commit diff and repository conventions.

**Privacy boundary**: `evals/e2e/index.json` stores only a content-free manifest for private tasks. No private prompts, file paths, commit messages, or diffs are committed to this public repository.

## Four Evaluation Arms

1. `none` — `CLAUDE.md`, `AGENTS.md`, and `.claude/rules` removed from `base_commit`; no Quipu hooks or MCP.
2. `claude_md` — `CLAUDE.md` / `AGENTS.md` kept at `base_commit`; no Quipu hooks or MCP.
3. `quipu` — `CLAUDE.md` / `AGENTS.md` removed; Quipu enabled via hooks (`SessionStart`, `UserPromptSubmit`) + MCP (`auto` mode memories from pre-cutoff snapshot).
4. `claude_md_quipu` — `CLAUDE.md` / `AGENTS.md` at `base_commit` + Quipu hooks & MCP (`auto` mode).

## Anti-Leakage Guarantees

1. **Workspace isolation**: Every run exports `base_commit` via `git archive` into a fresh single-commit git repository, making post-cutoff git history structurally inaccessible to Claude Code.
2. **Pre-cutoff replay (`e2e-snapshot`)**: Reuses `evals/realsession.Replay` on sessions strictly older than `cutoff` (`StartedAt < cutoff`):
   - Primary source (`--transcripts-dir`): real `~/.claude/projects/` JSONL transcripts.
   - Fallback source (`--repo-dir`, used when historical Claude Code transcripts are unavailable): reconstructs chronological pre-cutoff transcripts strictly from `git log <base_commit>` (`< cutoff`), **explicitly excluding `CLAUDE.md` / `AGENTS.md` / rule-file diffs** so Quipu cannot cheat by paraphrasing hand-written rule files.
3. **Leakage audit & purge**: `e2e-snapshot` checks every extracted memory in the snapshot against `target_commit` hash prefixes, target-exclusive files/env vars, and commit subject overlap, logging and purging any leaks into `leak_audit.json` before runs start.
4. **Blind judging (`grade_e2e.py`)**: Shuffles runs, replaces run/arm names with opaque blind IDs (`cand-<hash>`), redacts arm strings, and withholds injection logs from the rubric judge. Misled-by-memory auditing runs as a separate pass on `injected_memories.json`.

## Usage

### 1. Build binaries on `de` (or any Go 1.25+ host)

```bash
go build -o /tmp/quipu ./cmd/quipu
go build -o /tmp/e2e-snapshot ./evals/e2e/cmd/e2e-snapshot
```

### 2. Build pre-cutoff snapshots (outside any git repo)

```bash
export QUIPU_EVAL_PRIVATE=/tmp/quipu-eval-private
mkdir -p -m 700 "$QUIPU_EVAL_PRIVATE/e2e/snapshots"

for tid in quipu-01-healthcheck-listen quipu-02-qdrant-search-params; do
  /tmp/e2e-snapshot \
    --task-dir "evals/e2e/tasks/$tid" \
    --repo-dir /path/to/quipu \
    --out-dir "$QUIPU_EVAL_PRIVATE/e2e/snapshots/$tid"
    # Add --transcripts-dir ~/.claude/projects when real transcripts are available
done
```

### 3. Run pilot (2 tasks × 4 arms × 2 runs)

```bash
python3 evals/e2e/run_e2e.py \
  --pilot \
  --runs 2 \
  --model sonnet \
  --quipu-bin /tmp/quipu \
  --snapshot-root "$QUIPU_EVAL_PRIVATE/e2e/snapshots" \
  --repo-map "quipu=/path/to/quipu" \
  --grade-host de \
  --out-dir "$QUIPU_EVAL_PRIVATE/e2e/pilot-run"
```

### 4. Blind grade & generate cost estimate

```bash
python3 evals/e2e/grade_e2e.py \
  "$QUIPU_EVAL_PRIVATE/e2e/pilot-run" \
  --out-md evals/e2e/pilot/pilot-report.md \
  --out-json evals/e2e/pilot/pilot-summary.json
```
