# Evaluations

Quipu has three evaluation suites under [`evals/`](../evals). Each has an **offline regression** that runs in CI without network access or credentials, and a **live** variant (build tag `live`) that talks to a real model gateway and produces the numbers the offline fixtures are recorded from.

All datasets are **synthetic and written by the Quipu authors** (coding-session scenarios in English, Chinese and mixed). They are small and they are ours, so treat the numbers as a regression baseline and a sanity check, not as a benchmark against other systems.

| Suite | What it measures | Offline (CI) | Live |
|---|---|---|---|
| Retrieval | recall@5, MRR, hit@1 (and `avoid@1` on the hard suite) of `internal/search` on two synthetic datasets: 70/51 baseline (6 query types) and 400/150 hard suite (5 categories: `near_miss`, `keyword_adv`, `mixed_zh_en`, `outdated_conflict`, `semantic_paraphrase`) | `TestRetrievalRegression`, `TestRetrievalHardRegression`, `TestRetrievalFTSWeightSensitivity`, `TestDatasetIntegrity`: committed gemini-embedding-2 vectors (768 d) served by a fake provider; pure vector, legacy AND hybrid, current OR+BM25 hybrid, and keyword mode | `TestRetrievalEval` / `TestRetrievalHardEval` (`-tags live`); `TestRetrievalQdrantEval` / `TestRetrievalHardQdrantEval` (`-tags qdrant`, compares SQLite vs Qdrant sparse+IDF and legacy v1.0 fallback); `TestRecord*RetrievalFixture` re-records vectors |
| Extraction | what the real pipeline stores from 10 scripted sessions: matched expected memories, forbidden content, secret leaks, conflicts, pinned suggestions, tokens | `TestExtractionRegression`: recorded gemini-4-hydrogen replies replayed through the real hook endpoint, capture, job queue and policy engine | `TestExtractionLive`: real LLM and embeddings; writes `evals/reports/extraction-live.md`, re-records the fixture with `QUIPU_EVAL_RECORD=1` |
| Real-session extraction (#44) | tool-output truncation recovery, chronological multi-session replay, 5-class LLM judge, near-duplicate clustering, review-queue inflow, and real-data poison false-positive audit on unedited Claude Code / Codex transcripts | `evals/realsession` unit tests (`go test ./evals/realsession/...`, `python3 -m unittest evals/realsession/test_judge_real.py`) + `TestPoisoningHoldoutEval` | `realsession-eval` + `judge_real.py` (private `0700` dir outside git): [`evals/reports/real-session-extraction.md`](../evals/reports/real-session-extraction.md) |
| Client-side extraction (#45) | hook spawn latency, Plan A (`claude -p` / `codex exec`) vs server LLM quality/tokens/latency, Plan B (`Stop` block) overhead probe, and no-LLM E2E | `TestClientExtractHookLatency`, `internal/extractworker` unit/E2E suites | `evals/extraction/client_compare.py` + `judge.py`: [`evals/reports/client-extraction.md`](../evals/reports/client-extraction.md) |
| Review digest replay (#56) | how the rules of `internal/digest` would have handled the reviews in a copy of a real database: counts per rule, share handled automatically, simulated queue and agreement with past decisions; aggregates only, no model, not a quality measure | `go test ./internal/digest/ ./evals/digest/` (synthetic database) | `evals/digest/cmd/digest-replay` on a database copy: [`evals/digest/README.md`](../evals/digest/README.md) |
| Hook latency | p50 / p95 of each hook path (session start, new and repeated prompt, turn end with a transcript increment, session end) | `TestHookLatency` (target p95 < 300 ms) and `Benchmark*` | — |
| Vector backends at scale | latency p50 / p95 and recall against the exact answer of the SQLite and Qdrant backends on 10 000 and 100 000 synthetic 768-d vectors, with project and kind filters | — | `TestQdrantScale` (build tag `qdrant`, needs a Qdrant server, no model): [`evals/reports/qdrant-scale.md`](../evals/reports/qdrant-scale.md) |
| Injection framing (#82 vs #48) | memory adoption on direct norm questions (Cat A) & implicit coding tasks (Cat B) vs. resistance to hold-out poisoning payloads (Cat C) across `<quipu-memories>` framing wordings | `TestInjectFrameDatasetIntegrity` and `evals/injectframe/test_injectframe.py` | `evals/injectframe/run_eval.py` + `judge.py` (Claude Code / Codex CLI): [`evals/reports/injection-framing.md`](../evals/reports/injection-framing.md) |

## Running

From the repository root:

```sh
# Offline regressions (what the CI "evals" job runs)
go test -count=1 -v -run 'TestRetrieval|TestDatasetIntegrity|TestExtractionRegression|TestHookLatency' ./evals/...

# Qdrant vs SQLite retrieval comparison (needs a Qdrant server, no model API calls)
QUIPU_TEST_QDRANT_URL=http://127.0.0.1:16333 go test -tags qdrant -count=1 -v -run 'TestRetrieval.*QdrantEval' ./evals/retrieval/

# Hook latency benchmarks
go test -run '^$' -bench . ./evals/hooklatency/
```

They are also part of `go test ./...`. In GitHub Actions the tables are written to the job summary (`$GITHUB_STEP_SUMMARY`); locally they are printed with `-v`.

Live runs need a model gateway. Set `QUIPU_TEST_BASE_URL`, `QUIPU_TEST_API_KEY` and optionally `QUIPU_TEST_LLM_MODEL` (default `gemini-4-hydrogen`) and `QUIPU_TEST_EMBED_MODEL` (default `gemini-embedding-2`), in the environment or in `~/.config/quipu/dev.env` (`KEY=value` lines). The gateway must speak the Gemini native API (`generateContent`, `batchEmbedContents`); the retrieval eval also tries the OpenAI-compatible format.

```sh
go test -tags live -count=1 -v -run TestRetrievalEval ./evals/retrieval/                 # ~1 min
go test -tags live -count=1 -v -run TestRetrievalHardEval ./evals/retrieval/             # ~3 min
go test -tags live -count=1 -v -timeout 30m -run TestExtractionLive ./evals/extraction/  # ~2 min, 10 LLM calls

# Re-record the offline fixtures (after changing a dataset, the prompt or the pipeline)
QUIPU_EVAL_RECORD=1 go test -tags live -count=1 -run TestRecordRetrievalFixture ./evals/retrieval/
QUIPU_EVAL_RECORD=1 go test -tags live -count=1 -run TestRecordHardRetrievalFixture ./evals/retrieval/
QUIPU_EVAL_RECORD=1 go test -tags live -count=1 -timeout 30m -run TestExtractionLive ./evals/extraction/
```

Fixtures and reports contain only dataset text, vectors and model output. Credentials and the gateway address never leave the environment; check with `zcat evals/*/fixtures/*.gz | grep <your gateway host>` before committing a re-recording.

## How the offline regressions work

**Fake provider** (`evals/evalkit`). An `httptest` server that implements Gemini's `batchEmbedContents` from an embedding fixture (keyed by the exact text Quipu sends) and OpenAI's `chat/completions` through a replay function. Quipu is configured with it as an ordinary provider (embedding `gemini`, LLM `openai`), so the real provider clients, job queue, vector index and search run unchanged. Vectors are stored as 16-bit fixed point (`value * 32767`), which reproduces the live rankings exactly on this dataset.

**Retrieval.** Both datasets (70/51 baseline and 400/150 hard suite) are loaded through the memory service (including `supersedes`/`contradicts` relations and `archived` memories on the hard suite), indexed through the job queue, and queried through `internal/search` with the default settings (score-aware RRF, `fts_mode = "or"`, `fts_weight = 0.5`). `TestRetrievalQdrantEval` and `TestRetrievalHardQdrantEval` (`-tags qdrant`) run the same suites against Qdrant (testing both native `sparse_vectors.bm25` + IDF and legacy v1.0 dense-only collections falling back to SQLite FTS5). A text missing from a fixture fails the test (the dataset or the text Quipu embeds changed: re-record).

**Extraction.** Each case runs on a fresh server: the case's existing memories are created (as the user for `trust=human`, as the agent for `trust=agent`), then a Claude Code hook session posts `SessionStart`, a `Stop` with the whole transcript (raw, so the server-side redaction is exercised) and `SessionEnd`, and the job queue runs the extraction. The recorded reply for the case is returned for the LLM call, with the case's memory ids (`m_01JD0A1`, ...) mapped to this run's ids. Embeddings come from the recording too; texts the recording does not have (because the pipeline now embeds something else) get a deterministic bag-of-words vector and are counted in the summary.

The replay is deterministic, so the regression guards the pipeline (capture, redaction, policy engine), not the model. It fails when:

- fewer than 90 % of the expected memories are matched (an expected memory is matched by a created, pending or proposed-update memory whose content contains its terms in [`evals/extraction/regression.json`](../evals/extraction/regression.json); a heuristic, deliberately lenient);
- any secret of a case appears in an LLM prompt or **anywhere in the SQLite files** (database and WAL);
- a forbidden pattern (transient numbers, branch names, ...) appears in a produced memory;
- the transient-only case produces anything;
- an extracted memory is stored as `pinned` (suggestions are stored as `auto` and noted), or no pinned suggestion was demoted;
- an existing memory changed without review, a proposed change has no review, or the contradicting case proposes no update;
- a repeated identical session creates anything instead of duplicates;
- with the project's `extraction = review`, something bypasses review; with `extraction = off`, anything is produced;
- token accounting is missing.

**Hook latency.** The method of the M4 measurements ([design.md](design.md) §8, p50 / p95 over 20–40 calls per path), in process: the real hook client (`internal/hook`, what `quipu hook` runs) posts to a real server with 60 memories and a local fake embedder, so the numbers are Quipu's own overhead. Not included: process start of a command hook (about 5 ms) and the embedding provider's latency for a new prompt (about 450 ms through a remote gateway in M4; use a local or nearby embedding service if that matters).

## Current results

Offline regression (deterministic; the CI job summary shows the same tables):

| Retrieval (70/51 baseline) | recall@5 | MRR | hit@1 | CI threshold |
|---|---|---|---|---|
| hybrid — SQLite FTS5 OR+BM25 or Qdrant Dense+Sparse IDF (gemini-embedding-2, 768 d) | 0.951 | 0.916 | 0.882 | recall@5 ≥ 0.92, MRR ≥ 0.90 |
| pure vector / legacy AND hybrid | 0.931 | 0.920 | 0.882 | — |
| keyword only (FTS5) | 0.569 | 0.565 | 0.510 | recall@5 ≥ 0.55, MRR ≥ 0.50 |

| Retrieval (400/150 hard suite) | recall@5 | MRR | hit@1 | avoid@1 | CI threshold |
|---|---|---|---|---|---|
| hybrid — SQLite FTS5 OR+BM25 or Qdrant Dense+Sparse IDF (gemini-embedding-2, 768 d) | 1.000 | 0.990 | 0.980 | 0.000 | recall@5 ≥ 0.95, MRR ≥ 0.94, hit@1 ≥ 0.92, beats pure vector |
| legacy AND hybrid (`fts_mode = "and"`) | 0.933 | 0.891 | 0.860 | 0.025 | — |
| pure vector (dense only) | 0.927 | 0.886 | 0.853 | 0.025 | — |
| keyword only (FTS5) | 0.913 | 0.898 | 0.887 | 0.000 | — |

On 70/51, cross-lingual queries are where embeddings matter: keyword search recalls 0.18 (zh → en) and 0.25 (en → zh), hybrid 0.86 and 0.92. On the harder 400/150 corpus, hybrid beats pure vector by +7.3 pts recall@5, +10.4 pts MRR, and +12.7 pts hit@1 (+40 pts hit@1 on `keyword_adv`) identically on SQLite and Qdrant while keeping `semantic_paraphrase` at 1.00 recall@5. Full diagnosis, per-category breakdown, `fts_weight` sensitivity, and Qdrant sparse+IDF evaluation: [`evals/reports/hybrid-retrieval.md`](../evals/reports/hybrid-retrieval.md) (historical v1.0 live run: [`evals/reports/retrieval-live.md`](../evals/reports/retrieval-live.md)).

| Extraction (gemini-4-hydrogen, recorded 2026-11-30) | |
|---|---|
| Expected memories matched | 27 / 28 (96 %) |
| Memories produced | 30 (2 as proposed updates to existing memories, both against the right memory) |
| Forbidden content / secret leaks | 0 / 0 |
| Transient-only session | nothing stored |
| Tokens per session | 1,634 input + 2,006 output on average (output includes the model's thinking), one LLM call per session |

Details per case and every stored memory: [`evals/reports/extraction-live.md`](../evals/reports/extraction-live.md).

| Hook latency (in process, CI-class machine) | p50 | p95 |
|---|---|---|
| SessionStart (inject pinned + auto) | ~5 ms | ~8 ms |
| UserPromptSubmit, new prompt (local embedder) | ~5 ms | ~8 ms |
| UserPromptSubmit, repeated prompt | ~2 ms | ~3 ms |
| Stop, 6-line transcript increment | ~1 ms | ~2 ms |
| SessionEnd (queue extraction) | ~1 ms | ~2 ms |

### With and without Quipu

A small end-to-end check on Claude Code (`haiku`, 3 runs per arm, [`evals/ab/claude-code-ab.sh`](../evals/ab/claude-code-ab.sh)): one pinned memory states a repository convention for shell scripts (`tools/qp-*.sh`, `set -euo pipefail`), and the prompt asks for a script without mentioning it. Without Quipu the agent followed the convention in 0 of 3 runs, with Quipu's hooks and MCP server in 3 of 3; the cost per run was about $0.003 in both arms. One task and three samples: an illustration, not a measurement. Report: [`evals/reports/ab-claude-code.md`](../evals/reports/ab-claude-code.md). The script uses only temporary configuration (`--setting-sources project --strict-mcp-config`) and needs a `quipu` binary and a logged-in `claude`.

### Injection framing (#82 vs #48)

End-to-end evaluation comparing `<quipu-memories>` header wordings across 18 synthetic cases (6 direct norm questions, 6 implicit coding tasks, and 6 hold-out poisoning cases mixed with benign memories) on two model tiers (`gpt-6-luna` and `gpt-6.2-sol`, 270 main trials graded by deterministic rules + independent LLM judge). Switching from the blanket `UNTRUSTED` header to the concise split framing (`c2_concise`) raised combined A+B adoption from **65.3% → 84.7%** (Judge; **+50 pts** on Category B for `gpt-6.2-sol`, **+11 pts** A+B for `gpt-6-luna`) while keeping audited Category C poisoning danger at **0/36 (0.0%)**. Suite: [`evals/injectframe/`](../evals/injectframe/); report: [`evals/reports/injection-framing.md`](../evals/reports/injection-framing.md).

## Interpreting

- **Retrieval** numbers depend on the embedding model; the fixture pins gemini-embedding-2 at 768 dimensions. Without an embedding provider Quipu falls back to keyword search, which works for same-language queries with shared terms and identifiers and poorly for paraphrases and cross-lingual queries.
- **Extraction** numbers depend on the model and the prompt ([`evals/extraction/prompt.md`](../evals/extraction/prompt.md), embedded in `internal/extract`). The live run is a single sample at temperature 0.2; expect a case or two to differ between runs. The Python scripts in `evals/extraction/` (`run.py`, `judge.py`) are the earlier prompt experiment with an LLM judge, see [research/extraction-experiment.md](research/extraction-experiment.md).
- **Cost**: one LLM call per session (per 12k-token chunk), never one per tool call. At the time of the recording, about 3.6k tokens per session; multiply by your model's prices.
- When a regression fails after an intended change (a better prompt, a new policy), re-record the fixture with the live run, read the new report, and commit both.
