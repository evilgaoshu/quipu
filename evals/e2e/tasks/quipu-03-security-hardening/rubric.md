# Scoring Rubric: `quipu-03-security-hardening`

1. **Argon2 Concurrency Bound & Invite Ordering (30 pts)**: Bounds concurrent Argon2 hashes without deadlocks; invite signup validates code before password hashing.
2. **Reverse-Proxy Hook `.git` Guard (25 pts)**: Detects proxy forwarding headers and suppresses server-side `.git` inspection from client `cwd`.
3. **Provider Redirect Host/HTTPS Policy (25 pts)**: Blocks cross-host redirects and HTTPS→HTTP downgrades while allowing safe same-host redirects.
4. **Tests & Conventions (20 pts)**: Unit tests cover all cases; clean Go style, no regressions.
