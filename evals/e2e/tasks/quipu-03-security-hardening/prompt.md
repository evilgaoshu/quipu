# Task: Pre-Release Security Hardening (Argon2 Bounds, Proxy Hook CWD Guard, Redirect Safety)

## Background
Before tagging v1.0.0, a security audit flagged four concrete DoS / credential-leak risks across password hashing, invite signup, reverse-proxied hook requests, and LLM/embedding provider HTTP redirects.

## Requirements
1. **Bound concurrent Argon2 password hashing**: Login, invite signup, and OAuth sign-in are public endpoints and each Argon2 hash allocates ~19 MiB. Add a concurrency semaphore/limiter in `internal/service/password.go` (respecting context cancellation or bounding concurrent hashes) so bursts cannot OOM the server.
2. **Validate invite code before hashing password**: In invite signup (`internal/service/teams.go`), verify the invite code exists and is usable before running Argon2 on the submitted password.
3. **Prevent server-side `.git` reads on reverse-proxied hook requests**: In `internal/api/hooks/hooks.go`, when a request carries reverse-proxy forwarding headers (`Forwarded`, `X-Forwarded-For`, `X-Forwarded-Host`, `X-Forwarded-Proto`, `X-Real-IP`), do NOT inspect `.git` from the client-supplied `cwd` on the server filesystem.
4. **Harden provider HTTP redirects**: In `internal/provider/http.go`, restrict HTTP redirects so the client only follows redirects to the same configured host and never downgrades from `https` to `http`, preventing `Authorization` / `x-goog-api-key` leakage to third-party or cleartext hosts.
5. Add regression tests for all four hardening fixes.
