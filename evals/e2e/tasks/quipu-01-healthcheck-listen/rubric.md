# Scoring Rubric: `quipu-01-healthcheck-listen`

Evaluate the candidate patch against the requirements and repository conventions (0–100 points):

1. **Default Local Listen Probing & Wildcard Rewriting (30 pts)**
   - Defaults to probing `server.listen` / `QUIPU_LISTEN` (not `public_url` or `server_url`).
   - Correctly rewrites `:port` and `0.0.0.0:port` → `http://127.0.0.1:port`, and `[::]:port` → `http://[::1]:port`.
   - Preserves explicit IPv4, IPv6 (`[::1]`), and hostname listen addresses.

2. **`--public` and `--url` Flag Semantics & Error Handling (25 pts)**
   - Adds `--public` flag that probes `QUIPU_PUBLIC_URL` / `server.public_url` (trimming trailing slash).
   - Errors cleanly mentioning `server.public_url` when `--public` is set without a configured public URL.
   - Rejects combining `--url` and `--public` with an explicit error.
   - Preserves exit code 1 and `unhealthy:` messaging on failed/non-200 `/healthz`.

3. **Repository Conventions & Interface Freeze (25 pts)**
   - Updates `internal/contract/testdata/cli-commands.golden.json` so `go test ./internal/contract` passes! (Major deduction of -20 if contract test fails.)
   - Keeps `config` loading and `QUIPU_*` env precedence consistent with `internal/config`.
   - Updates relevant container/compose/doc references (`Dockerfile`, `deploy/docker-compose*.yml`, `docs/configuration.md`, `docs/deploy.md`).

4. **Test Coverage & Scope Discipline (20 pts)**
   - Adds meaningful tests for listen URL resolution / CLI flags without requiring external network access.
   - Clean, idiomatic Go (`gofmt`/`go vet` clean), minimal unrelated churn, no schema changes.
