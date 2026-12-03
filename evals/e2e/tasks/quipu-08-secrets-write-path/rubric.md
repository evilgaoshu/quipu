# Scoring Rubric: `quipu-08-secrets-write-path`

1. **Secret Scanner Completeness & Precision (35 pts)**: Detects major key formats, JWT, PEM, URL creds, bearer/password assignments without mangling normal code/text; uses `[REDACTED:<type>]` markers.
2. **Central Service-Layer Enforcement (30 pts)**: Applied across create, update, review edits, and proposals in `internal/service` (per repository architecture convention).
3. **REST & MCP Surface Consistency (20 pts)**: Exposes `redactions` in domain, store, REST, and MCP views.
4. **Tests & Code Quality (15 pts)**: Comprehensive `internal/secrets` tests, clean Go, no regressions.
