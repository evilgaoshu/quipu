# Changelog

All notable changes to Quipu are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Before 1.0, minor versions may
change the REST API, MCP tools and configuration; such changes are called out
under **Changed**. GitHub Releases also carry a generated list of commits.

## [Unreleased]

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

[Unreleased]: https://github.com/evilgaoshu/quipu/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/evilgaoshu/quipu/releases/tag/v0.1.0
