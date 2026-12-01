# Hybrid retrieval evaluation: OR+BM25 fusion and Qdrant sparse vectors

Date: 2026-12-01. Embedding model: `gemini-embedding-2` (768 dimensions, committed offline fixtures). Backends: SQLite (`modernc.org/sqlite` FTS5 + in-process float32 cosine) and Qdrant 1.20.2 (Docker, REST API over loopback).

This report documents the root-cause diagnosis of v1.0 hybrid retrieval (issue #43), the harder 400-memory / 150-query synthetic benchmark (issue #44), the OR+BM25 score-aware fusion fix, and the empirical evaluation and design decision for Qdrant native sparse vectors with IDF.

---

## 1. Root-cause diagnosis: why v1.0 `fts_weight` had no effect

In v1.0 (`evals/reports/retrieval-live.md`, 2026-11-30), four hybrid/dense configurations (`fts_weight` 0.5, 1.0, ~0, and OpenAI format) produced **identical** scores on the 70-memory / 51-query baseline (`recall@5 = 0.931`, `MRR = 0.920`, `hit@1 = 0.882`, same 4 misses `q17, q19, q38, q43`).

### Per-query FTS5 hit-count diagnosis

In v1.0, the hybrid keyword leg called `store.KeywordSearch` using `textseg.MatchQuery`, which **AND-ed** every segmented token — including English/Chinese stopwords and every overlapping CJK bigram. Any multi-word natural-language query failed to match unless a single memory contained every single token in the prompt.

| Dataset | FTS5 query strategy (limit=50) | Zero-hit queries | Zero-hit rate | Min | Median | Mean | Max | Relevant in hits |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| 70/51 | v1.0 raw AND (`MatchQuery`) | 45 / 51 | 88.2% | 0 | 0.0 | 0.12 | 1 | 6 / 51 (11.8%) |
| 70/51 | Naive OR (all `Terms` OR-ed) | 1 / 51 | 2.0% | 0 | 6.0 | 11.72 | 34 | 34 / 51 (66.7%) |
| 70/51 | Stopword-filtered OR+BM25 (`MatchAnyQuery`) | 4 / 51 | 7.8% | 0 | 3.0 | 3.80 | 16 | 32 / 51 (62.7%) |
| 70/51 | Active hybrid leg (SQLite / Qdrant sparse) | 4 / 51 | 7.8% | 0 | 3.0 | 3.59 | 15 | 32 / 51 (62.7%) |
| 400/150 | v1.0 raw AND (`MatchQuery`) | 147 / 150 | 98.0% | 0 | 0.0 | 0.02 | 1 | 3 / 150 (2.0%) |
| 400/150 | Naive OR (all `Terms` OR-ed) | 0 / 150 | 0.0% | 2 | 47.5 | 37.69 | 50 | 138 / 150 (92.0%) |
| 400/150 | Stopword-filtered OR+BM25 (`MatchAnyQuery`) | 0 / 150 | 0.0% | 1 | 29.0 | 29.50 | 50 | 138 / 150 (92.0%) |
| 400/150 | Active hybrid leg (SQLite / Qdrant fallback) | 0 / 150 | 0.0% | 1 | 17.0 | 17.39 | 36 | 138 / 150 (92.0%) |
| 400/150 | Active hybrid leg (Qdrant sparse+IDF) | 0 / 150 | 0.0% | 1 | 17.0 | 17.38 | 35 | 138 / 150 (92.0%) |

On 70/51, **100% of all non-`ident` queries (45/51)** returned 0 FTS5 hits under AND (`13/13 en-en`, `6/6 zh-zh`, `11/11 zh-en`, `12/12 en-zh`, `3/3 mixed`). Only the 6 single-token identifier queries (`q46`–`q51`) returned 1 hit each, and dense 768d vectors already ranked all 6 at `#1`. On the harder 400/150 corpus, v1.0 AND hit zero memories on **147/150 queries (98.0%)**.

### Why naive OR + unweighted RRF fails

Switching directly from AND to naive OR inside unweighted RRF (`1/(k+rank)`, `k=60`) **regressed** the 70/51 baseline sharply: at `fts_weight = 0.5`, recall@5 dropped from `0.931` to `0.725`, MRR from `0.920` to `0.683`, and hit@1 from `0.882` to `0.588` (`en-zh` fell `0.92 -> 0.38`, `zh-en` `0.77 -> 0.50`). Even at `fts_weight = 0.1`, MRR fell to `0.747`.

Two mechanisms caused this:
1. **Stopword and particle noise**: Unfiltered OR matched 10–34 random same-language documents on cross-lingual and natural-language queries (e.g. `en-zh` averaged 16.83 OR hits despite having zero relevant English tokens).
2. **Rank-only RRF ignores confidence margins**: With `k=60`, the dense rank #1 vs #2 gap is only `1/61 - 1/62 = 0.00026`, whereas a stray rank-#1 FTS hit adds `0.5/61 = 0.00820` (>30× larger). Even dense #50 + garbage FTS #1 (`1/110 + 0.5/61 = 0.01729`) outranked dense #1 alone (`0.01639`).

### Solution: stopword-filtered OR+BM25 + score-aware RRF

1. **Shared tokenization (`internal/textseg`)**:
   - `QueryTerms` strips high-noise CJK particles (`的/了/吗/呢/吧/啊/呀/啦`) as boundaries before bigramming, removes English/Chinese stopwords (with a safe fallback when all query terms are stopwords), and caps long prompts at `MaxQueryTerms = 32` prioritizing identifier-like and longer terms.
   - `CompoundPhrases` extracts multi-part identifiers, paths, flags, and error codes joined by `_`, `.`, `-`, `/`, `:` (including identifiers adjacent to CJK characters without spaces), emitted as quoted FTS5 phrases in `MatchAnyQuery` and hashed as distinct tokens in Qdrant sparse vectors.
   - `IndexTokens` preserves token multiplicity for BM25-TF counting.
2. **Score-aware hybrid fusion (`internal/search/search.go`)**:
   - Vector leg: `vector_weight * (0.2 + 0.8 * clamp(cos, 0, 1)) / (k + vecRank)` — preserves cosine confidence margins on semantic/cross-lingual winners while letting lexical evidence break dense near-miss ties.
   - Keyword leg: `fts_weight * cov * (bm25 / topBM25) / (k + kwRank)` — scale-invariant across SQLite FTS5 negative `bm25()` and Qdrant positive IDF-BM25, boosting exact compound-phrase and identifier matches while quadratically attenuating weak single-word generic overlaps.
   - `Signals.FTSPartial` accurately marks partial OR hits so prompt injection (`internal/inject`) never spam-injects weak keyword hits.
3. **1.x backward compatibility**:
   - `search.fts_mode` (`QUIPU_SEARCH_FTS_MODE`) defaults to `"or"`, with `"and"` available to restore legacy v1.0 AND-only behavior.
   - `textseg.MatchQuery` (AND) and `store.KeywordFilter.Any` (default `false`) are unchanged.
   - Keyword-only mode (no embedder) still returns exact AND hits first (`FTSPartial=false`), falling back to stopword-filtered OR+BM25 (`FTSPartial=true`).

---

## 2. Hard synthetic retrieval benchmark (400 memories / 150 queries)

To test realistic retrieval failure modes that the 70/51 baseline saturates, we added a 100% synthetic "Meridian" platform benchmark (`evals/retrieval/memories_hard.jsonl`, `queries_hard.jsonl`, and `fixtures/embeddings-hard-gemini-embedding-2-768.json.gz`, verified clean by `TestDatasetIntegrity` with `secrets.Scan` and PII/path checks).

- **Corpus (400 memories)**: 390 `active` + 10 `archived`; 15 `supersedes` relation pairs and 5 `contradicts` pairs.
  - Memory distribution by primary stress area: `keyword_adv` (98), `mixed_zh_en` (100), `near_miss` (82), `outdated_conflict` (60), `semantic_paraphrase` (60).
- **Queries (150 total, 30 per category)**:
  - `near_miss` (30): dense sibling shards, environments, codenamed services, tenant overrides, S3/Helm configs differing only by key identifiers.
  - `keyword_adv` (30): natural-language queries containing opaque error codes (`E-41xx`, `ERR_SYNC_73xx`, `GW-50xx`), ADRs, incident IDs, config keys, symbols, CLI flags, feature gates, and 3 single-token `ident` queries.
  - `mixed_zh_en` (30): bilingual Chinese + ASCII identifiers (`RPC_ERR_91xx`, `CHG-6xx`, Redis prefixes, headers, Helm files, v2 vs v3 hooks/middlewares, composite indexes) plus `zh-en` and `en-zh` cross-lingual queries.
  - `outdated_conflict` (30): 15 superseded pairs (active old + replacement), 6 active-only queries with archived obsolete distractors (checked for zero archived leaks), 4 explicit `statuses=["archived"]` audit queries (must use keyword leg since Qdrant/vector indexes only store active memories), and 5 contradicting policy/spec pairs.
  - `semantic_paraphrase` (30): pure conceptual paraphrases (`en-en`, `zh-zh`, `zh-en`, `en-zh`) with thematic distractors where keyword overlap is minimal.

---

## 3. Retrieval comparison tables

### 3.1 Baseline dataset (70 memories / 51 queries, `gemini-embedding-2` 768d)

| Config | Mode | Recall@5 | MRR | Hit@1 | easy | hard | en-en | zh-zh | zh-en | en-zh | mixed | ident | Misses |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|
| Pure vector (SQLite / Qdrant) | dense | 0.931 | 0.920 | 0.882 | 0.96 | 0.87 | 1.00 | 1.00 | 0.77 | 0.92 | 1.00 | 1.00 | q17, q19, q38, q43 |
| Old hybrid AND (`fts_mode=and`) | hybrid-and | 0.931 | 0.920 | 0.882 | 0.96 | 0.87 | 1.00 | 1.00 | 0.77 | 0.92 | 1.00 | 1.00 | q17, q19, q38, q43 |
| **New hybrid (SQLite FTS5 OR+BM25)** | hybrid | **0.951** | **0.916** | **0.882** | 0.96 | **0.93** | 1.00 | 1.00 | **0.86** | 0.92 | 1.00 | 1.00 | q17, q19, q43 |
| **New hybrid (Qdrant Dense+Sparse IDF)** | hybrid | **0.951** | **0.916** | **0.882** | 0.96 | **0.93** | 1.00 | 1.00 | **0.86** | 0.92 | 1.00 | 1.00 | q17, q19, q43 |
| **New hybrid (Qdrant v1.0 FTS5 fallback)** | hybrid | **0.951** | **0.916** | **0.882** | 0.96 | **0.93** | 1.00 | 1.00 | **0.86** | 0.92 | 1.00 | 1.00 | q17, q19, q43 |
| Keyword only (no embedding) | keyword | 0.569 | 0.565 | 0.510 | 0.67 | 0.33 | 0.81 | 0.75 | 0.18 | 0.25 | 1.00 | 1.00 | 25 queries |

On 70/51, new hybrid raises recall@5 from `0.931` to `0.951` (hard queries `0.87 -> 0.93`, `zh-en` `0.77 -> 0.86`, resolving `q38`) while keeping MRR (`0.916` vs CI floor `0.90`) and hit@1 (`0.882`) intact. Keyword-only also improves from `0.559 / 0.528 / 0.451` to `0.569 / 0.565 / 0.510` (+5.9 pts hit@1).

### 3.2 Hard dataset (400 memories / 150 queries, `gemini-embedding-2` 768d)

#### Overall

| Config | Mode | Recall@5 | MRR | Hit@1 | Avoid@1 | near_miss | keyword_adv | mixed_zh_en | outdated_conflict | semantic_paraphrase | Archived leaks | Misses |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|
| Pure vector (SQLite / Qdrant) | dense | 0.927 | 0.886 | 0.853 | 0.025 | 1.00 | 0.80 | 0.97 | 0.87 | 1.00 | 0 | 11 queries |
| Old hybrid AND (`fts_mode=and`) | hybrid-and | 0.933 | 0.891 | 0.860 | 0.025 | 1.00 | 0.83 | 0.97 | 0.87 | 1.00 | 0 | 10 queries |
| **New hybrid (SQLite FTS5 OR+BM25)** | hybrid | **1.000** | **0.990** | **0.980** | **0.000** | **1.00** | **1.00** | **1.00** | **1.00** | **1.00** | 0 | **0** |
| **New hybrid (Qdrant Dense+Sparse IDF)** | hybrid | **1.000** | **0.990** | **0.980** | **0.000** | **1.00** | **1.00** | **1.00** | **1.00** | **1.00** | 0 | **0** |
| **New hybrid (Qdrant v1.0 FTS5 fallback)** | hybrid | **1.000** | **0.990** | **0.980** | **0.000** | **1.00** | **1.00** | **1.00** | **1.00** | **1.00** | 0 | **0** |
| Keyword only (no embedding) | keyword | 0.913 | 0.898 | 0.887 | 0.000 | 1.00 | 1.00 | 1.00 | 1.00 | 0.57 | 0 | 13 queries |

#### Per-category breakdown (`Recall@5 / MRR / Hit@1`)

| Category | Pure vector | Old hybrid (AND) | New hybrid (SQLite) | New hybrid (Qdrant sparse) | New hybrid (Qdrant v1.0 fallback) | Keyword only |
|---|---|---|---|---|---|---|
| `near_miss` | 1.00 / 0.97 / 0.93 | 1.00 / 0.97 / 0.93 | **1.00 / 1.00 / 1.00** | **1.00 / 1.00 / 1.00** | **1.00 / 1.00 / 1.00** | 1.00 / 0.98 / 0.97 |
| `keyword_adv` | 0.80 / 0.67 / 0.57 | 0.83 / 0.70 / 0.60 | **1.00 / 0.98 / 0.97** | **1.00 / 0.98 / 0.97** | **1.00 / 0.98 / 0.97** | 1.00 / 1.00 / 1.00 |
| `mixed_zh_en` | 0.97 / 0.92 / 0.90 | 0.97 / 0.92 / 0.90 | **1.00 / 1.00 / 1.00** | **1.00 / 1.00 / 1.00** | **1.00 / 1.00 / 1.00** | 1.00 / 1.00 / 1.00 |
| `outdated_conflict` | 0.87 / 0.87 / 0.87 | 0.87 / 0.87 / 0.87 | **1.00 / 1.00 / 1.00** | **1.00 / 1.00 / 1.00** | **1.00 / 1.00 / 1.00** | 1.00 / 1.00 / 1.00 |
| `semantic_paraphrase` | 1.00 / 1.00 / 1.00 | 1.00 / 1.00 / 1.00 | **1.00 / 0.97 / 0.93** | **1.00 / 0.97 / 0.93** | **1.00 / 0.97 / 0.93** | 0.57 / 0.50 / 0.47 |

Key gains over pure vector on 400/150 (identical on SQLite and Qdrant):
- Overall: **+7.3 pts Recall@5** (`0.927 -> 1.000`), **+10.4 pts MRR** (`0.886 -> 0.990`), **+12.7 pts Hit@1** (`0.853 -> 0.980`), **0/150 misses** (down from 11), **0.000 `avoid@1`** (down from 0.025).
- `keyword_adv`: **+40 pts Hit@1** (`0.57 -> 0.97`), **+31 pts MRR** (`0.67 -> 0.98`), **+20 pts Recall@5** (`0.80 -> 1.00`).
- `outdated_conflict`: **+13 pts** across all metrics (`0.87 -> 1.00`) — active superseded pairs resolve cleanly and explicit `statuses=["archived"]` audit queries succeed via the keyword leg.
- `semantic_paraphrase`: preserves `1.00` Recall@5 (`0.97` MRR / `0.93` Hit@1 vs keyword-only `0.57 / 0.50 / 0.47`).

### 3.3 `fts_weight` sensitivity sweep (`fts_mode="or"`)

| Dataset | `fts_weight` | Recall@5 | MRR | Hit@1 | Avoid@1 | `keyword_adv` (R@5/MRR/H@1) | `semantic_paraphrase` (R@5/MRR/H@1) | Misses |
|---|---:|---:|---:|---:|---:|---|---|---:|
| 70/51 | `1e-9` | 0.931 | 0.920 | 0.882 | — | — | — | 4 |
| 70/51 | `0.3` | 0.931 | 0.917 | 0.882 | — | — | — | 4 |
| **70/51** | **`0.5` (default)** | **0.951** | **0.916** | **0.882** | — | — | — | **3** |
| 70/51 | `0.8` | 0.951 | 0.906 | 0.863 | — | — | — | 3 |
| 70/51 | `1.0` | 0.951 | 0.896 | 0.843 | — | — | — | 3 |
| 400/150 | `1e-9` | 0.953 | 0.912 | 0.880 | 0.025 | 0.80 / 0.67 / 0.57 | 1.00 / 1.00 / 1.00 | 7 |
| 400/150 | `0.3` | 1.000 | 0.984 | 0.973 | 0.000 | 1.00 / 0.93 / 0.90 | 1.00 / 0.98 / 0.97 | 0 |
| **400/150** | **`0.5` (default)** | **1.000** | **0.990** | **0.980** | **0.000** | **1.00 / 0.98 / 0.97** | **1.00 / 0.97 / 0.93** | **0** |
| 400/150 | `0.8` | 1.000 | 0.990 | 0.980 | 0.000 | 1.00 / 1.00 / 1.00 | 1.00 / 0.95 / 0.90 | 0 |
| 400/150 | `1.0` | 1.000 | 0.977 | 0.953 | 0.008 | 1.00 / 1.00 / 1.00 | 1.00 / 0.90 / 0.80 | 0 |

*(Note: on 400/150, `fts_weight = 1e-9` scores `0.953` vs pure vector's `0.927` because the 4 explicit `statuses=["archived"]` queries have no dense vectors so the non-empty OR keyword leg still returns them even at tiny weight.)*

`fts_weight` now smoothly trades off lexical precision vs semantic paraphrase ranking, and the existing default **`fts_weight = 0.5`** sits cleanly at the Pareto optimum across both datasets (`0.951/0.916/0.882` on 70/51; `1.000/0.990/0.980` on 400/150).

---

## 4. Qdrant sparse vectors + IDF: evaluation and architecture decision

Because Qdrant is Quipu's recommended backend for team and server deployments, we evaluated whether to move the keyword leg onto Qdrant native sparse vectors (`modifier: "idf"`) instead of running SQLite FTS5 OR+BM25 alongside Qdrant dense search.

### Decision: Ship Qdrant sparse+IDF via `POST /points/query/batch` + client-side fusion

1. **Exact quality parity**: Client-side tokenization using `internal/textseg` (`IndexTokens` + `QueryTerms` + lowercased `CompoundPhrases`, hashed with FNV-1a uint32 and BM25-TF weighted `k1=1.2, b=0.75, avgdl=32`, paired with Qdrant server-side `modifier: "idf"`) matches SQLite FTS5 OR+BM25 identically to three decimal places on both 70/51 (`0.951 / 0.916 / 0.882`) and 400/150 (`1.000 / 0.990 / 0.980` across all 5 categories).
2. **Scale latency and overhead (`N = 10k` and `N = 50k`, 768d, 20 projects, 5 kinds, Qdrant 1.20.2)**:

| Scale | Filter | SQLite FTS5 OR+BM25 | Qdrant `points/query/batch` (dense+sparse) | Speedup |
|---|---|---:|---:|---:|
| 10,000 | all projects | 17.9 ms p50 | **3.05 ms p50** | 5.9× |
| 10,000 | 1 project (5%) | 5.7 ms p50 | **1.51 ms p50** | 3.8× |
| 50,000 | all projects | 90.5 ms p50 (107.8 ms p95) | **3.97 ms p50** (8.46 ms p95) | **22.8×** |
| 50,000 | 1 project + kind (1%) | 28.1 ms p50 (34.4 ms p95) | **5.16–5.57 ms p50** | **5.1–5.4×** |

- **Ingest overhead at 50k**: `+3.8%` (`8.51 s -> 8.84 s`), zero extra SQLite queries (sparse vectors are built from the same `memories.content` rows already read during upsert/migration).
- **Memory overhead at 50k**: `+33.8 MiB` resident in Qdrant (`149.9 -> 183.7 MiB`, ~690 B/doc).
- Extrapolating to 100k–500k (Qdrant's target scale), pure-Go SQLite FTS5 OR scales linearly to ~180–900 ms while Qdrant `points/query/batch` stays under 15 ms.

3. **Why Qdrant server-side Prefetch + RRF (`points/query`) was rejected**:
   - Worse retrieval quality (`0.716 / 0.651` vs `0.784 / 0.692` at `w=0.3` on 70/51; even with extreme `weights: [10.0, 0.1]`, Qdrant's rank-only RRF lets a weak sparse #1 + dense #2 beat dense #1 because weights scale inside the denominator).
   - Cannot run Quipu's score-aware cosine/BM25/coverage fusion.
   - Erases per-leg `Signals.VectorRank`, `Signals.VectorScore`, and `Signals.FTSRank`, breaking the 1.x explainable-injection contract.
   - Using `POST /points/query/batch` executes both dense and sparse queries in **one HTTP round trip** with identical payload pre-filtering (`project_id`, `kind`, `mode`, `trust`), returning both scored candidate lists so `internal/search` runs one unified score-aware fusion path for both SQLite and Qdrant.

4. **Why SQLite FTS5 stays**:
   - Qdrant only indexes `status = 'active'` memories; queries requesting `archived`, `pending`, or `deleted` memories still run against SQLite FTS5.
   - No-embedder deployments, `index.backend = "sqlite"`, and embedding/Qdrant outage fallbacks continue to rely on SQLite FTS5.
   - Legacy v1.0 Qdrant collections (which have an unnamed dense vector and cannot have `sparse_vectors` added in-place via `PATCH /collections/{name}`) are detected automatically via `GET /collections/{name}`: `HasSparse` returns `false`, writes stay dense-only with zero errors or forced rebuilds, and searches transparently fall back to SQLite FTS5 OR+BM25 (`qdrant:hybrid-fts5-fallback` above, identical quality). New Qdrant collections combine the unnamed default dense vector (`""`) with named `sparse_vectors.bm25` (`modifier: "idf"`), keeping legacy `/points/search` and `with_vector: [""]` SQLite copy-back 100% compatible.

---

## 5. Reproducing

```sh
# Offline CI regressions (70/51 baseline, 400/150 hard suite, fts_weight sweep, zero network calls)
go test -count=1 -v ./evals/retrieval/

# Qdrant vs SQLite comparison (including sparse+IDF and legacy v1.0 FTS5 fallback)
docker run -d --rm --name quipu-qdrant-eval -p 127.0.0.1:16333:6333 qdrant/qdrant:v1.20.2
QUIPU_TEST_QDRANT_URL=http://127.0.0.1:16333 \
  go test -tags qdrant -count=1 -v -run 'TestRetrieval.*QdrantEval' ./evals/retrieval/
docker rm -f quipu-qdrant-eval
```
