# Retrieval eval (live)

> Historical v1.0 baseline (AND-only FTS5, where 45/51 queries had 0 FTS hits so all 4 hybrid/dense rows were identical). For the updated OR+BM25 score-aware hybrid retrieval, the 400/150 hard suite, and Qdrant sparse+IDF results, see [`hybrid-retrieval.md`](hybrid-retrieval.md).

Date: 2026-11-30. Embedding model: gemini-embedding-2, 768 dimensions. Dataset: 70 memories, 51 queries (synthetic, written by the Quipu authors; see docs/research/embedding.md).

| config | mode | recall@5 | MRR | hit@1 | easy | hard | en-en | zh-zh | zh-en | en-zh | mixed | ident | p50 ms | not fully recalled |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| hybrid-768 (default, fts_weight 0.5) | hybrid | 0.931 | 0.920 | 0.882 | 0.96 | 0.87 | 1.00 | 1.00 | 0.77 | 0.92 | 1.00 | 1.00 | 294.3 | q17, q19, q38, q43 |
| hybrid-768 (fts_weight 1.0) | hybrid | 0.931 | 0.920 | 0.882 | 0.96 | 0.87 | 1.00 | 1.00 | 0.77 | 0.92 | 1.00 | 1.00 | 285.2 | q17, q19, q38, q43 |
| dense-768 (fts_weight ~0) | hybrid | 0.931 | 0.920 | 0.882 | 0.96 | 0.87 | 1.00 | 1.00 | 0.77 | 0.92 | 1.00 | 1.00 | 281.2 | q17, q19, q38, q43 |
| hybrid-768 via openai format | hybrid | 0.931 | 0.920 | 0.882 | 0.96 | 0.87 | 1.00 | 1.00 | 0.77 | 0.92 | 1.00 | 1.00 | 275.2 | q17, q19, q38, q43 |
| keyword only (no embedding) | keyword | 0.559 | 0.528 | 0.451 | 0.65 | 0.33 | 0.85 | 0.75 | 0.18 | 0.17 | 1.00 | 1.00 | 1.9 | q01, q07, q12, q16, q17, q18, q19, q20, q21, q22, q23, q24, q25, q28, q32, q33, q34, q35, q36, q37, q39, q40, q42, q43, q44 |
