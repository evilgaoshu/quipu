# Scoring Rubric: `quipu-04-reviews-dropped-summary`

1. **Migration Numbering & Schema Hygiene (25 pts)**: Uses a valid migration number in the right range (e.g., 0031 for hooks/reviews), does NOT modify existing migrations, adds nullable column only.
2. **Supersede Persistence & API Exposure (25 pts)**: Persists `reviews.supersede` only for handled add-reviews with proposed supersedes; exposes optional `supersede` field on `ReviewView`.
3. **Injection Dropped Summaries (25 pts)**: Populates `memories` summary map for `details.dropped` IDs with proper permission scoping.
4. **OpenAPI & Contract Sync (25 pts)**: Updates `docs/openapi.yaml` and passes `go test ./internal/contract`.
