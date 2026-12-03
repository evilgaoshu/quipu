# Task: Fix `quipu healthcheck` Default Probe Target for Container Deployments

## Background
When Quipu is deployed in Docker/container environments behind HTTPS reverse proxies with `QUIPU_PUBLIC_URL` (or `server.public_url`) configured, `quipu healthcheck` currently probes `cfg.ServerURL()`, which resolves to the public HTTPS URL. Inside a container, probing the external public domain can route out through the internet, fail hairpin NAT, or fail before TLS/proxy routing is up—causing false-negative container health checks.

## Requirements
1. By default (when neither `--url` nor `--public` is passed), `quipu healthcheck` should probe the server's **local listen address** (`server.listen` / `QUIPU_LISTEN`, default `127.0.0.1:7737`), ignoring `QUIPU_PUBLIC_URL` / `server.public_url` and `QUIPU_SERVER_URL`.
2. Rewrite wildcard listen hosts to loopback when forming the HTTP probe URL:
   - empty host (e.g. `:8080`) or `0.0.0.0` (e.g. `0.0.0.0:8080`) → `http://127.0.0.1:<port>`
   - IPv6 wildcard `::` (e.g. `[::]:8080`) → `http://[::1]:<port>`
   - explicit hosts (e.g. `127.0.0.1:9090`, `[::1]:9090`, `10.0.0.2:8080`) stay as-is with `http://`.
3. Add a boolean `--public` flag to `quipu healthcheck` that opts into probing `server.public_url` / `QUIPU_PUBLIC_URL`:
   - If `--public` is passed and `server.public_url` / `QUIPU_PUBLIC_URL` is unset, return a clear error mentioning `server.public_url`.
   - `--url` and `--public` must be mutually exclusive (return an error such as `cannot use --url and --public together`).
   - Explicit `--url` continues to override config and environment variables.
4. Update any deployment/container files, documentation, and interface snapshots affected by this CLI flag and behavior change, following all repository conventions.
5. Add unit/CLI tests covering IPv4/IPv6 listen address rewriting, `--public`, `--url`, and error cases. Do not leave failing tests.
