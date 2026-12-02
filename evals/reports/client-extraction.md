# Client-Side Extraction Evaluation Report (#45)

> Date: 2026-12-02 · Branch: `feat/client-extraction` · Status: Experimental (may change in 1.x)

## 1. Summary

This report evaluates **Plan A** (server-orchestrated, client-executed headless extraction via `quipu extract-worker`) on:

1. **Hook latency** (`evals/hooklatency`, measured on this machine, including real detached worker spawning and `QUIPU_HOOK_DISABLE=1` recursion guard);
2. **End-to-end correctness & security boundaries** (measured via automated integration tests with a real no-LLM Quipu server, `hook.Run`, isolated `ClaudeRunner`/`CodexRunner` wrappers, and server-side policy engine);
3. **Extraction quality, token usage, cost, and latency comparison** across platform LLM (`gemini-4-hydrogen`) and local headless `claude -p` (`haiku`, `sonnet`) on `evals/extraction/cases` and >= 5 private local sessions, plus the **Plan B** (`Stop` hook `decision: block`) overhead probe.

> **Environment note on live model runs:** This build environment does not have the `claude` CLI, `codex` CLI, `~/.config/quipu/dev.env`, `~/.claude/projects/*/*.jsonl`, or SSH access to host `de`. Accordingly, all local deterministic benchmarks and automated E2E/security suites were executed directly here, while live `claude -p`, live `gemini-4-hydrogen` comparison on private real sessions, and the live Plan B probe are **pending execution on the author's local machine** using the reproducible harness committed at `evals/extraction/client_compare.py`. No live model numbers are fabricated below.

---

## 2. Hook Latency (Measured)

Command:

```bash
go test -run 'TestHookLatency|TestClientExtractHookLatency' -v ./evals/hooklatency/
```

In-process hook client (`internal/hook`) against a real Quipu server (SQLite WAL, 60 memories, n = 40 per path). Process startup of a command hook (~5 ms) is not included.

| Path | p50 (ms) | p95 (ms) | max (ms) | Target |
|---|---:|---:|---:|---|
| `SessionStart` (new session, inject pinned + auto) | 31.7 | 34.6 | 49.7 | < 300 ms |
| `UserPromptSubmit` (new prompt) | 16.6 | 20.6 | 23.4 | < 300 ms |
| `UserPromptSubmit` (repeated prompt) | 13.0 | 15.6 | 17.1 | < 300 ms |
| `Stop` (6-line transcript increment) | 10.2 | 11.7 | 12.7 | < 300 ms |
| `SessionEnd` (baseline server queue extraction) | 5.8 | 7.0 | 7.9 | < 300 ms |
| **`SessionEnd` (`extractor = "auto"`, no LLM + real detached spawn)** | **5.7** | **7.2** | **8.9** | **< 300 ms** |
| **`SessionStart` (`QUIPU_HOOK_DISABLE=1` recursion guard)** | **0.0** | **0.0** | **0.1** | **< 300 ms** |

**Takeaway:** Spawning a detached background worker (`fork+exec` + `Process.Release()`, detached stdio and session) adds **+0.2 ms** at p95 (7.2 ms vs 7.0 ms baseline) — well below the 300 ms hook budget. The recursion guard (`QUIPU_HOOK_DISABLE=1`) short-circuits in **< 0.1 ms** with zero HTTP calls or disk I/O.

---

## 3. Automated End-to-End & Security Verification (Measured)

Executed via `go test ./...` (all packages pass, including `internal/contract`, `internal/store/upgrade_test.go`, `internal/api/hooks`, `internal/hook`, `internal/extractworker`):

| Verification Area | Test Coverage | Result |
|---|---|---|
| Mode dispatch (`server`, `auto` with/without LLM, `client`) | `TestClientExtractionModes` | PASS |
| Lease exclusivity, expiry & reclaim, token verification, cross-agent isolation | `TestClientExtractionClaimSubmitAndSecurity`, `TestClientExtractionLeaseExpiryRetryAndChunking` | PASS |
| Server-side secret redaction, exact/near dedupe, conflict review, `pinned -> auto` downgrade, poisoning defense, server-owned provenance | `TestClientExtractionClaimSubmitAndSecurity` | PASS |
| Invalid JSON fails visibly without advancing `extracted_seq`; retry capped at `MaxClientAttempts = 3` | `TestClientExtractionLeaseExpiryRetryAndChunking` | PASS |
| Multi-chunk sequential extraction (chunk 2 retrieves chunk 1 memory in `existing_memories`) & `retain = "none"` cleanup | `TestClientExtractionLeaseExpiryRetryAndChunking` | PASS |
| Recursion prevention (`QUIPU_HOOK_DISABLE=1` blocks HTTP calls, stdout, and worker spawning) | `TestHookRecursionGuard` | PASS |
| Headless runner isolation (`claude -p`: `--setting-sources project`, empty `--settings`, `--strict-mcp-config`, empty `--mcp-config`, `QUIPU_HOOK_DISABLE=1`; `codex exec`: temp `CODEX_HOME`, `--ephemeral`, `--sandbox read-only`, `QUIPU_HOOK_DISABLE=1`) | `TestClaudeRunnerIsolationAndParsing`, `TestCodexRunnerIsolationAndParsing` | PASS |
| Full E2E with no-LLM server (`extractor = "auto"` + project `extraction = "review"` -> `hook.Run` Stop/SessionEnd -> worker -> fake `claude` -> review queue + provenance + `client:claude-code/<model>`) | `TestEndToEndNoLLMServerHookAndWorker` | PASS |

---

## 4. Quality, Tokens, Cost, and Latency Comparison

### 4.1 Committed Server Baseline (`evals/extraction/cases`, 10 synthetic cases)

Reference baseline from `evals/reports/extraction-live.md` and `docs/research/extraction-experiment.md` (prompt v2):

| Arm | Dataset | JSON Valid | Memories Produced | Expected Matched / Recall | Judge Usable Rate | Avg Input Tok | Avg Output Tok | Avg Latency | Est. Cost / Session |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Server `gemini-4-hydrogen` (Gemini native, `extraction-live.md`) | 10 synthetic | 10/10 | 30 | 27/28 (96%) | 100% | 1,634 | 2,006 (incl. thinking) | ~11.6 s | ~$0.0055 |
| Server `gemini-4-hydrogen` (OpenAI format, `extraction-experiment.md`) | 10 synthetic × 2 | 20/20 | 61 (30.5/run) | 100% | 100% | 1,656 | 1,884 (incl. thinking) | 8.3 s | ~$0.0052 |
| Client `claude -p --model haiku` | 10 synthetic | *Pending local run* | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* |
| Client `claude -p --model sonnet` | 10 synthetic | *Pending local run* | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* |
| Server `gemini-4-hydrogen` | >= 5 private local sessions | *Pending local run* | *Pending* | — (judge only) | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* |
| Client `claude -p --model haiku` | >= 5 private local sessions | *Pending local run* | *Pending* | — (judge only) | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* |
| Client `claude -p --model sonnet` | >= 5 private local sessions | *Pending local run* | *Pending* | — (judge only) | *Pending* | *Pending* | *Pending* | *Pending* | *Pending* |

### 4.2 Analytical Plan A vs Plan B Cost Comparison

For a typical 20-turn coding session (~40,000 cumulative input tokens in the active conversation context, ~3,000 tokens in the newly added unextracted fragment):

| Metric | Plan A (`claude -p --model haiku`) | Plan A (`claude -p --model sonnet`) | Plan B (in-session `Stop` hook `decision: block` on Sonnet) |
|---|---|---|---|
| Prompt tokens billed per extraction | ~4,500 (prompt v2 + existing + fragment) | ~4,500 | ~40,000+ (full active session context) |
| Output tokens | ~350 | ~350 | ~400–600 (summary + MCP tool call + reply) |
| List-price equivalent per trigger | ~$0.005 | ~$0.019 | ~$0.020 (with 90% cache hit) to ~$0.13 (cold) |
| User-visible interruption | None (detached background process) | None | High (extra turn after user expects completion; possible MCP tool approval prompt) |
| Cross-harness reliability | High (`claude -p`, `codex exec`) | High | Low (Codex `exec` blocks unapproved MCP writes; Antigravity/Gemini/Cursor lack equivalent Stop-block semantics) |

---

## 5. Reproducing the Pending Live Runs Locally

Run the following on a machine with `claude`, `~/.config/quipu/dev.env`, and `~/.claude/projects/*/*.jsonl` (outputs for private sessions go to `/tmp/quipu-client-eval`, never inside the git repository):

```bash
# 1. Synthetic 10 cases + >= 5 real local sessions (server gemini-4-hydrogen vs claude haiku vs sonnet)
python3 -I evals/extraction/client_compare.py \
  --include-server \
  --models haiku,sonnet \
  --real-sessions ~/.claude/projects \
  --real-limit 5 \
  --out-dir /tmp/quipu-client-eval

# 2. Score synthetic cases with the existing judge (reuses evals/extraction/judge.py)
python3 -I evals/extraction/judge.py /tmp/quipu-client-eval/client-eval-claude-haiku.jsonl
python3 -I evals/extraction/judge.py /tmp/quipu-client-eval/client-eval-claude-sonnet.jsonl

# 3. Plan B Stop-hook decision:block micro-experiment
python3 -I evals/extraction/client_compare.py --plan-b --model haiku

# 4. Real `claude` E2E against a no-LLM Quipu server
TMP=$(mktemp -d)
QUIPU_HOME="$TMP/qhome" QUIPU_ADMIN_PASSWORD=test-pass-123 \
  quipu init --non-interactive --provider none
QUIPU_HOME="$TMP/qhome" QUIPU_LISTEN=127.0.0.1:17745 QUIPU_CAPTURE_EXTRACTOR=auto \
  quipu serve >"$TMP/serve.log" 2>&1 &
# Create agent, send a real `claude -p` session with quipu hooks installed, verify
# memory appears in `GET /v1/memories` / `GET /v1/reviews` with provenance and
# `extraction_runs.model = "client:claude-code/..."`.
```
