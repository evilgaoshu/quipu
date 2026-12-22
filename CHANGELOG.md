# Changelog

All notable changes to Quipu are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). From 1.0 on, the REST API, MCP
tools, CLI, configuration, hook entry points and data directory only change in
backward-compatible ways within a major version; deprecations are announced
here under **Deprecated** at least one minor release before removal (see
[docs/compatibility.md](docs/compatibility.md)). Before 1.0, minor versions
could change these interfaces; such changes were called out under **Changed**.
GitHub Releases also carry a generated list of commits.

Starting with the next release (after 1.0.0), each version entry includes a
**Contributors** section crediting everyone who contributed to that release —
including bug reports, issues, documentation, reviews, testing and code (see
[CONTRIBUTING.md](CONTRIBUTING.md#contributor-recognition)):

```markdown
### Contributors

Thanks to everyone who contributed to this release: @alice (bug reports, docs), @bob (code, review).
```

## [Unreleased]

### Changed

- **Passwordless local solo `quipu init` & `quipu open` flow** (#42):
  - When `server.listen` binds only to loopback (`127.0.0.1`, `::1`, or `localhost`), interactive `quipu init` no longer prompts for an admin Web password and points users to `quipu open` for local Web console access (and reminds them to run `quipu user passwd` and enable 2FA before exposing the server remotely or adding users). Non-loopback `server.listen`, `--password-stdin`, `QUIPU_ADMIN_PASSWORD(_FILE)`, and `--temporary-password` keep their existing behavior.
  - `quipu serve` logs a startup warning (and banner notice) when starting on a non-loopback address or with a remote `server.public_url` while an admin account has no Web login password.
  - The Web login page shows a localized hint ("Using locally? Run `quipu open` to sign in without a password." / "本机使用可运行 `quipu open` 免密登录。") when opened on a loopback host.
  - Updated Quickstart, `docs/harness-setup.md`, and `docs/deploy.md` to guide solo local users through the passwordless `quipu open` flow while keeping password + 2FA requirements prominent for team and public deployments.

### Security

- **Hardened `POST /v1/auth/local-ticket` against reverse-proxy loopback spoofing** (#42):
  - `POST /v1/auth/local-ticket` and `quipu open` no longer rely on `X-Forwarded-For` to distinguish local requests from reverse-proxied traffic arriving with `RemoteAddr` `127.0.0.1`. Local ticket redemption is now disabled whenever `server.listen` is non-loopback, `server.public_url` is set to a non-loopback URL, or the TCP peer matches `server.trusted_proxies`, and additionally requires a loopback `Host` header and strict loopback `Origin` (never accepting `server.public_url`) alongside existing proxy-header checks.
  - Added defense-in-depth `403` rules for `/v1/auth/local-ticket` in `deploy/nginx.conf` and `deploy/Caddyfile`.
  - Audited rejected/failed local-ticket attempts (`auth.local_ticket_failed`, without logging ticket values) and empty-password login attempts (`auth.login_failed`) so all authentication events in passwordless state are recorded in the audit log.

### Fixed

- **Extraction deduplication safety & missing-target update inference** (#87): near-duplicate extracted memories (similarity ≥ `dedupe_threshold` with a different content hash) now compare material tokens (numbers/units, versions, backtick code/commands/paths, CLI flags, EN/ZH negation polarity, explicit paths/URLs, and developer tool names) and route material changes to human review as `update` proposals instead of silently dropping them as duplicates; `op="update"` proposals missing `target_id` now infer the nearest memory at or above `conflict_threshold` as an `update` proposal before falling back to `add`, across both server-side and client-side extraction.

## [1.0.2] - 2026-12-22

Security release. On top of 1.0.1 it contains only the three fixes below and a
Go toolchain update, with no database migrations and no changes to REST routes,
MCP tools or CLI flags.
**Upgrading is recommended, especially for instances with team projects.**
Upgrade the server, and the CLI on every workstation and CI runner that runs
`quipu sync rules`: that fix is in the CLI.

### Security

All three let memory text that no person had confirmed reach an agent's context
or rule files. Each needs a valid credential with write access to the project;
none lets anyone without one in.

- **Agents could activate a memory that had not passed review** (0.1.0 –
  1.0.1, personal and team projects). An agent allowed to update memories could
  make a memory that was still waiting for review, or had been rejected, active
  without anyone's decision. This includes memories held back by the poisoning
  defense (1.0.1). Only a person's decision can activate such a memory now.
- **With `inject_trust = human`, your own agents' memories stayed injectable
  after other people changed them** (0.1.0 – 1.0.1, team projects). An
  unconfirmed memory written by you or your agents was still injected into your
  sessions after someone else had rewritten it. It now is only while nobody
  else has changed it.
- **`quipu sync rules` wrote unconfirmed pinned memories into rule files** of
  team projects that inject only human-confirmed memories (1.0.1). Rule files
  are read by coding agents as instructions. The default selection now follows
  the project's `inject_trust`.

Release binaries are now built with Go 1.26.12 (was 1.26.11), which fixes five
vulnerabilities in the standard library's HTTP and MIME code that `govulncheck`
reported as reachable: GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051
and GO-2026-7052.

### Changed

What you may notice after upgrading:

- **Some memories stop being injected until a person confirms them** (**Mark as
  verified** in the Web UI): in team projects with `inject_trust = human`,
  unconfirmed memories of yours whose content, kind, mode, scope repos or
  paths, or expiry someone else has changed, or whose version history is
  incomplete (possible with some imports).
- **Agent calls on never-approved memories:** they can no longer make one
  active. A call that would have done so for a memory still waiting for review
  leaves it `pending`, and an agent restoring a rejected memory gets 403.
  People's own actions work as before.
- **Reviews:** rejecting a new memory now removes it even if it was archived or
  made active meanwhile, and approving one that was archived works instead of
  returning 409.
- **`quipu sync rules` without `--include`**, in a team project whose
  `inject_trust` is `human` (the default for teams) or cannot be read, writes
  only human-confirmed memories. The next run removes unconfirmed pinned
  entries from the managed block and lists them; until then `--check` fails for
  files that contain them. Files you sync with `--file` (for example
  `.cursor/rules/quipu.mdc`) need the same flag again. An `--include` you pass
  is used as before.

### After upgrading

Nothing already stored is changed. Please check:

- **Memories activated without approval** stay active. As a project manager,
  list `GET /v1/reviews?status=pending` and `?status=rejected` (follow
  `next_cursor`) and look for reviews of new memories (`action` is `add`) whose
  memory is `active` (`current.status`). If the review is pending, approve it
  to keep the memory or reject it to remove it; if it was rejected, delete the
  memory.
- **Rule files** that were synced with 1.0.1: run `quipu sync rules` again and
  review the change. Entries tagged `mode=pinned trust=agent` had not been
  confirmed when they were written.

### Contributors

Thanks to everyone who contributed to this release: @evilgaoshu (security, code, docs).

## [1.0.1] - 2026-12-04

Patch and onboarding release following 1.0.0: zero-key local setup, client-side
extraction, public demo with instant entry and guided tour, Qdrant first-class
and sparse hybrid search, memory provenance, poisoning defense, backup/restore,
and admin security hardening. All additions are backward-compatible within 1.x;
existing 1.0.0 databases roll forward automatically after creating a backup.

### Added

- **Zero-key, no-env solo onboarding & activation** (#81, #83, #95):
  - `quipu init` detects local `claude` / `codex` CLIs to offer background client-side extraction (`--extractor auto`, Experimental) when no LLM provider is configured, and offers to install and start the user background service (`--service`, Experimental).
  - `quipu mcp stdio` (Experimental) proxies MCP over stdio using `client.toml`, so `quipu install claude-code` and `quipu install codex` require no manual `QUIPU_API_KEY` export or literal keys in harness config files.
  - `quipu bootstrap` seeds initial memories from repository convention files (`CLAUDE.md`, `AGENTS.md`, `.cursorrules`, `.claude/CLAUDE.md`), Claude Code native project memory files, and optional redacted recent sessions (`--from-sessions`).
  - `quipu open` opens the local Web UI with a single-use, 60-second loopback-only ticket (`POST /v1/auth/local-ticket`, migration `0160_local_login_tickets.sql`).
  - Live 4-step Activation Checklist on the empty Web UI Memories page.
- **Client-side headless memory extraction** (#45): Experimental `quipu extract-worker` using server-rendered prompts and extraction leases (`POST /v1/extract/claim`, `POST /v1/extract/leases/{id}/submit`, migration `0140_client_extraction.sql`, `[capture].extractor = server|auto|client`) to run isolated `claude -p` or `codex exec` while enforcing secret scanning, deduplication, poisoning defense, provenance, and review policy server-side.
- **Rule-file sync & hook deduplication** (#46): `quipu sync rules` (Experimental) syncs confirmed/pinned project memories into managed blocks in `CLAUDE.md`, `AGENTS.md`, and `.cursor/rules/quipu.mdc`; `quipu hook` sends synced `quipu:id` tags so already-present memories are skipped from prompt injection (`in_rules_file`).
- **Public demo mode, instant entry & guided tour** (#58, #73, #95): `[demo]` configuration, `GET /v1/demo` (including `tour` target IDs), `POST /v1/auth/demo` one-click demo sign-in, first-visit auto-entry and dismissible 3-step guided tour bar in the Web UI, plus reproducible seed, hourly reset, systemd, and nginx templates in `deploy/demo/` for `demo.quipumem.com`.
- **Memory provenance** (#47): records git commit SHA, session ID, and retention-bound redacted verbatim excerpts (`migration 0110_memory_provenance.sql`) across hooks, capture, extraction, REST, MCP, and the Web UI.
- **Online backup, validated restore & scheduled snapshots** (#49): `quipu backup` (online-safe `VACUUM INTO`, `--gzip`, optional `--include-secret-key`), `quipu restore` (integrity and migration checksum validation with pre-restore safety backup), and `[backup]` scheduled snapshots in `quipu serve` surfaced in `quipu doctor`.
- **Qdrant as the recommended server backend & sparse hybrid search** (#59, #64, #70):
  - Searches filter by project, kind, mode and trust inside Qdrant (keyword payload indexes, created on start-up for existing collections too); results are still re-checked against SQLite. Memory changes keep payloads in sync through index jobs; outdated payloads are repaired on start-up and by `quipu reindex`.
  - Moving vectors back from Qdrant to SQLite without re-embedding: with `index.backend = sqlite` and `index.qdrant_url` still set, the next start (or `quipu reindex`) copies them.
  - Configurable `index.qdrant_hnsw_ef` and `index.qdrant_exact_threshold` selectivity-aware recall tuning for narrowed filters.
  - Client-side BM25-TF sparse vectors paired with Qdrant server-side IDF (`sparse_vectors.bm25`, single-RTT dense+sparse query, backward-compatible with v1.0 dense-only collections).
  - `quipu doctor` checks the Qdrant server, API key, and per embedding model the collection, dimension, payload indexes, and point count.
  - `deploy/docker-compose.yml` now runs Quipu with Qdrant (internal network, API key, health check); `deploy/docker-compose.sqlite.yml` is the variant without Qdrant; `docker-compose.qdrant.yml` is kept as an empty override.
- **Two-factor authentication, session management & step-up re-authentication** (#61, #62, #63):
  - TOTP (RFC 6238) for Web sign-in and the OAuth sign-in page (`quipu login`): enrol from Settings with a QR code, 10 one-time recovery codes, replay protection, per-user rate limiting, and secrets encrypted with the instance secret key. Administrators can require 2FA globally (`PUT /v1/settings/security`) and reset another user's (`DELETE /v1/users/{id}/2fa`, `quipu user reset-2fa`). API keys and OAuth tokens of agents are unaffected.
  - Forced password change (`must_change_password`, migration `0080`) for passwords set by someone else (`quipu init` stdin/`QUIPU_ADMIN_PASSWORD`, `quipu user add`, admin resets) and common-password rejection.
  - Active Web session listing/revocation for self and admins (`GET/DELETE /v1/auth/sessions`, `/v1/users/{id}/sessions`) and step-up re-authentication (`POST /v1/auth/reauth`, `auth.reauth_window`, migration `0081`) across sensitive routes.
- **Observability & capture health checks** (#80): incremental transcript parse statistics, `GET /v1/stats/report` (Experimental), and `quipu report usage` with low-parse-rate, zero-fragment, and hook-unreachable alerts in `quipu doctor`.
- **Web UI redesign, shell polish, i18n & bilingual README** (#71, #75, #92, #94): Specimen Stage visual theme across the site, docs, Web Console, and OAuth screens; top-right shell controls, version in sidebar footer, complete Simplified Chinese translations across UI pages and API enum labels, and bilingual `README.md` / `README.zh-CN.md` with light/dark architecture diagrams and Web UI screenshots.
- **Expanded evaluation suites** (#44, #45, #48, #59, #70, #82): Qdrant 10k/100k scale benchmark, 400/150 hard hybrid retrieval benchmark, 130-sample poisoning suite with dev/holdout split, injection-framing benchmark, Stage 1 real-session and client-extraction reports, and Stage 2 blind E2E evaluation harness.

### Changed

- **OR+BM25 hybrid retrieval fusion** (#70): hybrid search switches its keyword leg from FTS5 `AND` to stopword-filtered `OR+BM25` with score-aware RRF and compound-phrase/identifier boosting; `search.fts_mode` (`or|and`, default `or`) preserves backward compatibility.
- **Head+tail tool output truncation** (#79): transcript parsing preserves both the head (200 runes) and tail (400 runes) of long tool outputs instead of head-only truncation.
- **Extraction prompt refinement** (#87, #93): tightened extraction prompt to prefer `op: "update"` when extending existing memories, skip default framework boilerplate, and scope subdirectory rules accurately.

### Security

- **Memory poisoning defense** (#48): rule-based EN/ZH poisoning detector (`internal/poison`) wired into agent writes and extraction (routing detections to the review queue and audit log; per-project `poison_defense = review|warn|off`, default `review`) alongside hardened `<quipu-memories>` framing and tag neutralization.
- **Trusted proxies, request timeouts, CSP & provider key binding** (#35–#38, #61): `server.trusted_proxies` / `server.client_ip_header` right-to-left hop resolution, `server.read_timeout` and `server.import_read_timeout`, Content-Security-Policy with per-page style nonces, and endpoint binding on `PUT /v1/settings/providers` (changing `base_url` or provider requires re-supplying `api_key`).
- **Login CSRF** (#39): `POST /v1/auth/login` requires `Content-Type: application/json` (415 otherwise) and rejects cross-site browser requests (`Origin` / `Sec-Fetch-Site`, 403 `csrf_failed`).
- Upgraded `vitest` to v5 in `web/` to resolve `npm audit` findings in `tinypool` and `@vitest/mocker` (#40).

### Fixed

- **Injection framing adoption** (#82, #90): separated project context guidance from the anti-poisoning boundary in `<quipu-memories>` and MCP instructions so models reliably adopt recalled project conventions while keeping poisoning defenses intact.
- **Headless extraction runner isolation & config** (#83, #88, #93): disabled built-in tools in `ClaudeRunner` (`--tools ""`), restored `--setting-sources project` with allowlisted proxy/auth env forwarding from Claude settings, pinned `model_reasoning_effort = "low"` and selective provider config preservation in `CodexRunner`, and fell back to `codex` when `claude` is not on `PATH`.
- **`quipu healthcheck` local default** (#65): probes the local listen address (`127.0.0.1` / `[::1]`) by default instead of `QUIPU_PUBLIC_URL`, with an explicit `--public` flag.
- Resolved `staticcheck` findings across `internal/` (#40) and prevented Cloudflare email obfuscation from rewriting `/docs/` pages.

### Contributors

Thanks to everyone who contributed to this release: @evilgaoshu (code, docs, evals, design).

## [1.0.0] - 2026-12-01

The first stable release. Everything planned for 0.2 (team workflows in the
Web UI, injection log), 0.3 (statistics, decay, relations, more harnesses,
evaluations) and 1.0 (frozen interfaces, safe upgrades, MCP OAuth, several
machines per server, documentation site) ships in this release; there were no
separate 0.2 or 0.3 releases.

**Compatibility promise.** From 1.0.0 on, the REST API under `/v1` (described
in `docs/openapi.yaml`), the MCP tools, the CLI commands and flags, the
configuration keys and `QUIPU_*` variables, the hook entry points and the data
directory only change in backward-compatible ways within 1.x. Anything that
will go away is deprecated for at least one minor release first. The details,
and what is not covered (the Web UI, `internal/` packages, human-readable
output, ranking details, the database schema), are in
[docs/compatibility.md](docs/compatibility.md).

**Upgrading from 0.1.0.** Replace the binary (or rebuild the image) and
restart. On the first start, Quipu copies the database to
`quipu.db.bak-<schema version>-<UTC time>` in the data directory and then
applies the new migrations; if the copy cannot be written, it stops without
touching the database. Run `quipu migrate --dry-run` with the new binary to
see the pending migrations first. Downgrading is not supported: to go back,
restore the backup as `quipu.db` and start the old version. Existing hooks,
MCP entries, API keys and `client.toml` keep working without reinstalling.
Existing projects get the new `decay = flag` setting, which only marks stale
`auto` memories; nothing is demoted unless you choose `demote`.

### Added

- **MCP OAuth** (#29). A built-in OAuth 2.1 authorization server, following the MCP Authorization specification (revision 2026-07-28): protected resource metadata (RFC 9728) with a `WWW-Authenticate` challenge on `/mcp`, authorization server metadata (RFC 8414), Client ID Metadata Documents, Dynamic Client Registration (RFC 7591; can be turned off, rate limited), authorization code with mandatory PKCE S256, `iss` in the response (RFC 9207), resource indicators (RFC 8707), rotating refresh tokens with reuse detection, and revocation (RFC 7009). A server-rendered sign-in and consent page lets you pick the agent (new or existing), projects and permissions (read and inject by default). Tokens map to an agent and never exceed its grants, your role or the approved scope; API keys keep working. `GET/DELETE /v1/agents/{id}/oauth-grants` list and revoke authorizations. New `[oauth]` configuration section. Tested with Claude Code 2.1.332 and Codex CLI 0.172.0.
- **Several machines, one server** (#31). `quipu login <url>` signs in from a browser and stores an API key for this machine's agent in a `client.toml` profile; `quipu logout`, `quipu profile list|use`, `QUIPU_PROFILE`. The hook client and `quipu install` use the current profile. `quipu install --mcp-auth oauth` writes MCP entries without a key so the harness signs in with OAuth. See "Multiple machines and a remote server" in `docs/harness-setup.md` and the public deployment checklist in `docs/deploy.md`.
- **More harnesses.** `quipu install antigravity` (session-start injection and turn capture through Antigravity's hooks, MCP via `mcp_config.json`; from the documentation, not yet tested on a real install), `quipu install cursor` (MCP plus a `.cursor/rules/quipu.mdc` project rule; no hooks because Cursor drops `sessionStart` context), and `quipu install mcp --print` (a generic Streamable HTTP snippet for other MCP clients). Configuration examples for VS Code, Zed and Devin Desktop / Windsurf in `docs/harness-setup.md`.
- **Evaluations in CI.** Offline regressions for retrieval (committed gemini-embedding-2 vectors), extraction (recorded gemini-4-hydrogen replies replayed through the real pipeline) and hook latency, in a new `evals` CI job with results in the job summary; live variants with `-tags live`. See `docs/evals.md`.
- **README comparison** with Mem0 / OpenMemory, claude-mem, engram, basic-memory, Letta and Zep / Graphiti.
- **Statistics API**: `GET /v1/stats/overview`, `/v1/stats/injections` and `/v1/stats/usage` (memory counts, stale memories, trends, writers; injections, token budget use, approximate injection hit rate, most and never injected memories; extraction runs, tokens and provider calls by provider, model and purpose).
- **Memory decay**: project settings `decay` (`off`, `flag`, `demote`; default `flag`) and `decay_days` (default 90). Stale `auto` memories are flagged (`stale`, `?stale=true`); with `demote` a daily job switches stale agent-written memories to `manual` (versioned, restorable).
- **Memory relations**: `supersedes`, `related`, `contradicts` (`/v1/memories/{id}/relations`, MCP `memory_get` relations, `memory_add` `supersedes`). Superseded memories are no longer injected and rank lower in search. Approving an extraction conflict records the replacement.
- **Qdrant vector backend** (`index.backend = "qdrant"`), with `deploy/docker-compose.qdrant.yml`.
- Injection log: dropped candidates and the prompt threshold in `details`, memory summaries and hits per item, `GET /v1/injections?memory_id=`; `GET /v1/memories?ids=`; `SessionView.last_extraction`; `GET /v1/users?q=`; `GET /v1/reviews?session_id=`; `AuditEntry.target_name`.
- **Compatibility policy** for 1.x (`docs/compatibility.md`): what is frozen (REST `/v1`, MCP tools, CLI, configuration, hooks, data directory), what may be added, and the deprecation process (`Deprecation`, `Sunset` and `Link` response headers, log warnings, changelog).
- **OpenAPI 3.1 specification** of the REST API in `docs/openapi.yaml`, checked against the registered routes and Go types by contract tests, which also snapshot the MCP tools and the CLI command tree.
- Every `/v1` response carries `Quipu-Api-Version: 1`; `GET /healthz` reports `api_version`.
- **Safer upgrades.** Before migrating a database that holds data, Quipu copies it to `quipu.db.bak-<schema version>-<UTC time>` (newest three kept). New `quipu migrate` command: `--dry-run` lists pending migrations, `--no-backup`, `--json`. Databases made by every release since 0.1.0 are migrated and exercised in CI.
- **Documentation site** at [quipumem.com/docs](https://quipumem.com/docs/): quickstart, harness setup, configuration, deployment, the REST API reference rendered from the OpenAPI specification, compatibility, evaluations and security, with search.
- **Web UI pages** for the team features that the 0.1.0 backend already had, and for everything above: injection log (sessions, each injection with its memories, token costs, ranking signals in plain language, dropped candidates and extraction runs), teams with members, roles and one-time invitations (public `/invite/<code>` page), users (administrators), audit log with filters, import and export with a dry-run preview, promotion of personal memories into team projects, a statistics page with charts (each with a data table), memory relations, stale and superseded badges, per-memory injection history and project decay settings. In 0.1.0 these navigation entries showed a placeholder page.
- Reviews record whether an approved add with proposed `supersedes` actually replaced the old memory (`ReviewView.supersede`); the injection log's `memories` map also covers dropped candidates (#34).

### Changed

- Memories that another memory supersedes are no longer injected automatically and rank lower in search (score halved, `signals.superseded`); they stay readable and searchable.
- The hook client and `quipu install` read the server URL and key from the current `client.toml` profile when one exists; a `client.toml` written by 0.1.0 (top-level `server_url`, `api_key`, `[keys]`) is still read as before.
- Release binaries and the container image are built with Go 1.26.11 (`toolchain` line in `go.mod`); the minimum Go version for building from source stays 1.25, and the `go` command downloads the pinned toolchain automatically.
- Web UI pages are loaded on demand, which makes the initial download smaller.

### Security

- Password hashing (argon2id, about 19 MiB per hash) is limited to a few concurrent hashes, so the public sign-in, invitation sign-up and OAuth sign-in pages cannot be used to exhaust memory.
- Invitation sign-up checks the invitation code before hashing the password.
- Hook requests relayed by a reverse proxy (with forwarding headers) are no longer treated as coming from the server's own machine: the server no longer reads `.git` from the client-supplied working directory for them (command hooks send the repository and branch themselves, as before).
- The provider HTTP client follows redirects only to the configured host and never from `https` to `http`, so provider API keys (including Gemini's `x-goog-api-key` header) cannot be sent elsewhere.
- Built with a supported Go toolchain (1.26.11): Go 1.25 is out of support, and `govulncheck` reported reachable standard-library vulnerabilities that are fixed only in 1.26.
- The OAuth authorization server follows the MCP Authorization specification: PKCE S256 is mandatory, refresh tokens rotate and a replayed refresh token or authorization code revokes the authorization, tokens are bound to the `/mcp` resource and never exceed the agent's grants, the user's role or the approved scope, Client ID Metadata Documents are never fetched from private, loopback or link-local addresses, and sign-in is rate limited. See the public deployment checklist in `docs/deploy.md`.

### Fixed

- `make build` computes the version correctly when `/bin/sh` is dash.

## [0.1.0] - 2026-11-29

First public release: a single binary for one person or a small team.

### Added

- **Server and storage.** One static `quipu` binary (pure Go, `CGO_ENABLED=0`) serving the Web UI at `/`, the REST API at `/v1` and MCP (Streamable HTTP) at `/mcp`. SQLite in WAL mode with embedded, checksummed migrations. Listens on `127.0.0.1:7737` by default.
- **Memories.** Versioned memories with provenance (agent, session, repository, branch, excerpt), soft delete and restore, archival, `pinned` / `auto` / `manual` injection modes, trust levels (`human`, `agent`) and a review queue for agent changes.
- **Permissions.** Users, agents with API keys (only hashes stored), per-agent per-project grants (`read`, `inject`, `write`, `update`, `delete`); effective permissions are the intersection of the user's role and the agent's grant.
- **Retrieval.** Hybrid search: SQLite FTS5 (CJK bigrams) plus in-process vector search fused with RRF, permission re-checked before results are returned. Keyword-only search when no embedding provider is configured. Optional Qdrant backend. `quipu reindex`.
- **Providers.** `openai` (any OpenAI-compatible API) and `gemini` (native API) for chat and embeddings, configured in `config.toml`, `QUIPU_*` variables or the Web UI (API keys encrypted at rest with `secret.key`), with a connectivity test.
- **Harness integration.** `quipu install claude-code | codex | gemini-cli` writes hooks and the MCP server entry (merged, backed up, idempotent, `--dry-run`, `quipu uninstall`). Hooks inject pinned and relevant memories at session start and per prompt within a token budget, report sessions, and extracted memories are deduplicated and sent to review when they conflict. The `quipu hook` client fails open and stays fast. A Claude Code plugin lives in `integrations/claude-code/`.
- **Secrets.** Secrets are redacted in the hook client, before session fragments are stored, before text is sent to an LLM, on every memory write and on import.
- **Teams.** Teams with owner/admin/member/viewer roles, invitations, team projects that by default inject only human-confirmed memories and send agent writes to review, promotion of personal memories into team projects. `quipu team`, `quipu user`.
- **Audit log.** Every state change is recorded with actor, request metadata and a diff summary; `GET /v1/audit` with filters.
- **Import and export.** quipu-jsonl (lossless), Mem0 / OpenMemory exports and Markdown, with deduplication, secret scanning and dry runs. `quipu import`, `quipu export`.
- **Web UI.** Sign-in, memories (list, edit, version diff, restore), review queue, agents and grants, teams, audit log, import/export and provider settings, embedded in the binary.
- **CLI.** `init` (interactive or fully non-interactive: admin password, model provider), `serve` (prints the Web UI and MCP addresses and next steps), `service install` (systemd user unit or launchd agent), `agent`, `doctor`, `healthcheck`, `version`.
- **Deployment.** Release archives for Linux, macOS and Windows on amd64 and arm64 with `checksums.txt`, SBOMs and a keyless cosign signature; `install.sh` (`curl -fsSL https://quipumem.com/install.sh | sh`); a Dockerfile, Docker Compose file and reverse proxy examples (`docs/deploy.md`).

[Unreleased]: https://github.com/evilgaoshu/quipu/compare/v1.0.2...HEAD
[1.0.2]: https://github.com/evilgaoshu/quipu/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/evilgaoshu/quipu/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/evilgaoshu/quipu/compare/v0.1.0...v1.0.0
[0.1.0]: https://github.com/evilgaoshu/quipu/releases/tag/v0.1.0
