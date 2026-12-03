# Task: Add Configurable Qdrant Search Parameters and Selectivity-Aware Recall Tuning

## Background
At large scale (e.g. 100k vectors) with narrow project filters (~5% selectivity), Qdrant's default HNSW search experiences noticeable recall loss (~0.87 recall@50), while broad unfiltered searches remain fast and accurate. We need backwards-compatible per-query Qdrant search parameter tuning that recovers high recall on narrowed subsets without slowing down broad searches or requiring collection re-indexing.

## Requirements
1. Add two new `[index]` configuration settings (with corresponding `IndexConfig` fields `QdrantHNSWEf int` and `QdrantExactThreshold int`):
   - `index.qdrant_hnsw_ef` / env `QUIPU_QDRANT_HNSW_EF` (int, default `0` meaning auto; reject negative or non-integer values in validation).
   - `index.qdrant_exact_threshold` / env `QUIPU_QDRANT_EXACT_THRESHOLD` (int, default `10000`; `0` disables exact fallback; reject negative or non-integer values in validation).
   - Wire both into config loading, env overrides, validation, config template, and configuration/deployment docs.
2. Implement selectivity-aware Qdrant `points/search` `params` selection in `internal/index/qdrant.go`:
   - Maintain a lightweight cached per-project vector count per space from the SQLite vector/memory bookkeeping tables (invalidated on `Upsert`, `Delete`, `SyncMetadata`, and `DropSpace`/`Rebuild`).
   - Distinguish **broad** searches (matching all vectors in the space, i.e., all projects and no extra kind/status/etc. narrowing) vs **narrowed** searches (subset of projects or extra filter predicates).
   - Parameter selection rules:
     - When a search is **narrowed** and the estimated matching subset size is `<= exact_threshold` (with `exact_threshold > 0`), send `params: {"exact": true}` to Qdrant.
     - Otherwise, if `qdrant_hnsw_ef > 0`, always send `params: {"hnsw_ef": qdrant_hnsw_ef}` (for both broad and narrowed HNSW searches).
     - Otherwise (`qdrant_hnsw_ef == 0`, auto): on **broad** searches omit `params` entirely; on **narrowed** HNSW searches (above `exact_threshold` or when `exact_threshold == 0`), automatically raise `params: {"hnsw_ef": max(512, 4*k)}`.
3. Add thorough unit tests in `internal/config` and `internal/index` (against the fake Qdrant HTTP test server) verifying defaults, validation, broad vs narrowed params, exact fallback, explicit `hnsw_ef`, and cache invalidation on `SyncMetadata` and `Delete`.
