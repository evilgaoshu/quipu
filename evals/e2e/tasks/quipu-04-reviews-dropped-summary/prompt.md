# Task: Include Dropped Candidates in Injection Summaries and Persist Review Supersede Decisions

## Background
Two UX/API gaps remain in the injection log and review queue:
1. The session page currently makes an extra batch `GET /v1/memories?ids=...` call just to render summaries for memories listed in `details.dropped` of an injection log entry.
2. When approving an `add` review item that proposed `supersedes`, the actual supersede decision (`true` vs `false`) is not persisted on the review row, so handled review items cannot accurately display whether they superseded an older memory.

## Requirements
1. In the injection log API views (`internal/api/hooks/injections_view.go`), include memory summaries in the `memories` map for IDs referenced in `details.dropped` as well as injected items.
2. Add a forward-only SQLite migration (following the repository's migration numbering range conventions!) adding a nullable `supersede` column to `reviews`.
3. When approving an `add` review that proposed supersedes, persist the supersede boolean decision on the review record and expose it as optional `"supersede"` on `ReviewView` (present only when applicable; omitted otherwise and for older approvals).
4. Keep `docs/openapi.yaml`, `docs/api.md`, and contract tests (`go test ./internal/contract`) in sync, and update the Web UI review/session pages if appropriate.
