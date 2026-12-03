# Scoring Rubric: `quipu-02-qdrant-search-params`

Evaluate the candidate patch against the requirements and repository conventions (0–100 points):

1. **Configuration, Validation & Docs (25 pts)**
   - Adds `QdrantHNSWEf` (`qdrant_hnsw_ef` / `QUIPU_QDRANT_HNSW_EF`, default 0) and `QdrantExactThreshold` (`qdrant_exact_threshold` / `QUIPU_QDRANT_EXACT_THRESHOLD`, default 10000).
   - Validates non-negative integers and rejects invalid strings/negative values.
   - Updates `internal/config/template.go` and `docs/configuration.md` / `docs/deploy.md`.

2. **Selectivity-Aware Qdrant Search Params Logic (35 pts)**
   - Broad search with `hnsw_ef=0` omits `params`.
   - Narrowed search with subset `<= exact_threshold` (`> 0`) sends `{"exact": true}`.
   - Narrowed search above `exact_threshold` (or `exact_threshold == 0`) with `hnsw_ef=0` sends `{"hnsw_ef": max(512, 4*k)}`.
   - Explicit `hnsw_ef > 0` sends `{"hnsw_ef": ef}` on HNSW searches (while still allowing exact fallback when narrowed `<= exact_threshold`).

3. **SQLite Bookkeeping Count Cache & Invalidation (20 pts)**
   - Computes per-project counts from SQLite bookkeeping without extra Qdrant round-trips per query.
   - Correctly invalidates/updates cached counts on `Upsert`, `Delete`, and `SyncMetadata` (e.g. moving a memory between projects).

4. **Tests, Conventions & Code Quality (20 pts)**
   - Pure Go (`CGO_ENABLED=0`), clean concurrency safety on cache, tests use `httptest` fake Qdrant (no live Qdrant dependency in default `go test`).
   - Existing `internal/config` and `internal/index` tests remain green.
