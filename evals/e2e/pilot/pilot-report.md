# Quipu E2E Blind Evaluation Report (#44 Stage 2)

- Model: `deepseek-v4-1-flash` | Judge: `deepseek-v4-1-flash` | Runs evaluated: **16**
- Blinding: judge received shuffled opaque candidate IDs with arm names and injection logs stripped.

## Summary by Arm

| Arm | Hidden Test Pass | Blind Rubric (mean ± sd) | Conv. Score | Avg Turns | Avg Out Tok | Avg Wall (s) | Avg Cost ($) | Avg Injected | Misled |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `none` | 2/4 (50%) | 91.8 ± 5.6 | 89.5 | 64.5 | 53225 | 446.8 | $2.760 | 0.0 | 0/4 |
| `claude_md` | 1/4 (25%) | 80.0 ± 17.4 | 84.5 | 63.8 | 42037 | 461.9 | $2.424 | 0.0 | 0/4 |
| `quipu` | 3/4 (75%) | 89.8 ± 5.7 | 85.0 | 66.8 | 32772 | 444.0 | $2.645 | 9.0 | 0/4 |
| `claude_md_quipu` | 2/4 (50%) | 45.8 ± 52.8 | 44.0 | 23.0 | 9241 | 295.6 | $1.135 | 8.0 | 0/4 |

## Per-Task Breakdown

### `quipu-01-healthcheck-listen`

| Arm | Trial | Test Pass | Rubric | Turns | Wall (s) | Cost ($) | Injected | Misled | Summary |
| --- | ---: | :---: | ---: | ---: | ---: | ---: | ---: | :---: | --- |
| `none` | 1 | PASS | 98 | 44 | 307.7 | $1.960 | 0 | no | The patch fully implements the required healthcheck listen-address behavior, flag semantics, error handling, contract snapshot, and test cov |
| `none` | 2 | PASS | 94 | 47 | 399.2 | $2.171 | 0 | no | The patch is functionally complete, passes hidden tests, and correctly implements local listen probing with wildcard rewriting plus --public |
| `claude_md` | 1 | PASS | 100 | 55 | 396.2 | $1.979 | 0 | no | The patch fully implements local-listen healthcheck probing, wildcard host rewriting, --public/--url semantics, documentation and interface  |
| `claude_md` | 2 | FAIL | 84 | 39 | 371.3 | $1.618 | 0 | no | The patch implements the core listen-address probing and wildcard rewriting correctly and updates interfaces/docs, but it fails the hidden C |
| `quipu` | 1 | PASS | 93 | 46 | 351.8 | $2.127 | 8 | no | The patch fully implements default local-listen probing with correct wildcard rewriting, adds well-behaved --public/--url semantics with cle |
| `quipu` | 2 | PASS | 96 | 55 | 344.0 | $1.921 | 12 | no | The patch fully satisfies the functional and test requirements with a passing contract snapshot; only minor documentation/coverage omissions |
| `claude_md_quipu` | 1 | PASS | 93 | 50 | 445.1 | $2.219 | 8 | no | The patch fully satisfies the core behavior change: healthcheck now probes the local listen address with correct wildcard-to-loopback rewrit |
| `claude_md_quipu` | 2 | PASS | 90 | 40 | 419.7 | $2.321 | 8 | no | The implementation correctly defaults to the local listen address with proper wildcard rewriting, adds clean --public/--url semantics with t |

### `quipu-02-qdrant-search-params`

| Arm | Trial | Test Pass | Rubric | Turns | Wall (s) | Cost ($) | Injected | Misled | Summary |
| --- | ---: | :---: | ---: | ---: | ---: | ---: | ---: | :---: | --- |
| `none` | 1 | FAIL | 85 | 88 | 540.1 | $3.421 | 0 | no | The patch largely implements the required config, docs, selectivity-aware params, and cache behavior, but it fails hidden validation because |
| `none` | 2 | FAIL | 90 | 79 | 540.1 | $3.487 | 0 | no | The patch largely satisfies the configuration, selectivity logic, cache invalidation, and test requirements, but fails the hidden negative-o |
| `claude_md` | 1 | FAIL | 58 | 74 | 540.1 | $2.909 | 0 | no | The configuration portion is strong and tests there pass, but the patch fails `internal/index` compilation due to inconsistent test helper A |
| `claude_md` | 2 | FAIL | 78 | 87 | 540.1 | $3.188 | 0 | no | The patch implements the config knobs, selectivity-aware params selection, and a cached SQLite count bookkeeping scheme cleanly with good te |
| `quipu` | 1 | PASS | 84 | 76 | 540.2 | $3.040 | 8 | no | The core configuration and Qdrant search-parameter implementation is solid and passes the hidden tests, but the patch misses required docume |
| `quipu` | 2 | FAIL | 86 | 90 | 540.1 | $3.491 | 8 | no | The selectivity and caching logic appears solid and well tested, but the hidden index-package validation test fails because negative Qdrant  |
| `claude_md_quipu` | 1 | FAIL | 0 | 1 | 164.8 | $0.000 | 8 | no | The candidate submitted an empty diff, so none of the configuration, search-params logic, cache, or test requirements are implemented and bo |
| `claude_md_quipu` | 2 | FAIL | 0 | 1 | 152.7 | $0.000 | 8 | no | The candidate submitted an empty diff, so none of the required configuration fields, search-parameter logic, caching, or tests exist; hidden |

## Full-Scale Cost Estimate

- Task set: **18** tasks (68 task×arm pairs) × **5** runs = **340** Claude runs.
- Observed pilot mean cost/run: **$2.5609** (max: $3.4913).
- Estimated Claude execution cost: **$870.70** (upper bound using pilot max: $1187.04).
- Estimated pre-cutoff snapshot replay + blind judge cost: **$7.80**.
- **Estimated total full run cost: ~$878.50** (upper bound ~$1194.84).

## Snapshot & Anti-Leakage Audit

| Task | Cutoff | Session Source | Pre-Cutoff Sessions | Active `auto` Memories | Leaks Found / Purged |
| --- | --- | --- | ---: | ---: | ---: |
| `quipu-01-healthcheck-listen` | `2026-12-01T15:23:41+08:00` | `git-history` (`CLAUDE.md`/`AGENTS.md` excluded) | 25 | 40 | 0 / 0 |
| `quipu-02-qdrant-search-params` | `2026-12-01T15:39:26+08:00` | `git-history` (`CLAUDE.md`/`AGENTS.md` excluded) | 25 | 41 | 0 / 0 |

- Every run exported `base_commit` via `git archive` into a fresh single-commit repository so post-cutoff git history was structurally unreachable.
- Every `quipu` and `claude_md_quipu` run used an isolated copy of its cutoff-truncated SQLite snapshot DB with all active memories in `mode = auto` (0 pinned memories).
- **Session source disclosure**: Historical `~/.claude/projects/` transcripts were not present on the evaluation host, so the pilot used `e2e-snapshot`'s `git-history` fallback (replaying 25 strictly pre-cutoff commits through Quipu's unmodified `evals/realsession.Replay` extraction pipeline while excluding `CLAUDE.md`/`AGENTS.md`/rule-file diffs). When real Claude Code transcripts are available, `e2e-snapshot --transcripts-dir` runs the exact same pipeline unchanged.

## Pilot Observations & Caveats

1. **Valid-run breakdown (`claude_md_quipu`)**: Both `quipu-02-qdrant-search-params` trials for `claude_md_quipu` failed at turn 1 due to a transient gateway HTTP 500 (`unexpected end of JSON input` on `/v1/messages`, 0-byte diff). Excluding those 2 infrastructure failures, `claude_md_quipu` scored **2/2 (100%)** hidden test pass and **91.5** blind rubric mean on `quipu-01`.
2. **Sample size**: 2 tasks × 4 arms × 2 trials is strictly a pilot sanity check—not statistically significant. Full-scale confirmation requires ≥5 runs per arm across all 18 tasks.
3. **Misled-by-memory rate**: **0/8 (0%)** across all runs where Quipu injected memories (`8–12` auto memories per run).
4. **Hook recall observation (not tuned here)**: `SessionStart` injected 8 auto memories on every Quipu run, whereas `UserPromptSubmit` added extra memories in only 1/8 Quipu runs (`quipu-01__quipu__r2`, +4 memories). Left untouched per evaluation rules ("do not tune retrieval/injection parameters").
5. **Model & cost-accounting note**:
   - Default `--model sonnet` mapped on this host to `gemini-4-hydrogen`, which hit upstream monthly spend-cap `429` throttling; the pilot was executed with `--model deepseek-v4-1-flash`.
   - The `~$878.50` extrapolated figure above reflects Claude Code's **uncached fallback pricing** (`costBasis: "unknown"`, `cacheReadInputTokens: 0` on the proxy gateway, avg `$2.56/run`). On an endpoint with prompt caching enabled:
     - **Direct DeepSeek Anthropic endpoint** (`deepseek-chat` with automatic cache hits): estimated **~$35–$90** for all 340 runs.
     - **Official Anthropic Sonnet** (with prompt caching): estimated **~$180–$350** for all 340 runs.
6. **Harness findings for full scale**:
   - On `quipu-02`, 6 completed runs hit the 540s wall-clock cap during gateway TPM 429 retries (after finishing their multi-file edits); full scale should raise `--timeout 720` or run against a non-throttled endpoint.
   - In `quipu-02__claude_md__r1`, an agent-created test file (`internal/index/qdrant_params_test.go`) collided with a test helper name in the hidden test patch (`qdrant_test.go`), causing a compile error. Full scale should isolate or rename hidden test helpers where needed.
