<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="site/public/assets/logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="site/public/assets/logo-light.svg">
    <img alt="Quipu" src="site/public/assets/logo-light.svg" width="320">
  </picture>
</p>

**Transparent, auditable memory for coding agents, for individuals and small teams.**

Quipu remembers what your coding agents learn (conventions, decisions, procedures, gotchas) and gives it back to them at the right moment through harness hooks and MCP. Every memory is traceable to the session that produced it and versioned. Every agent has its own permissions, and what an agent writes is trusted less than what a person confirmed. Every injection is logged with the reason it was chosen and its token cost. Teams get roles, a review queue and an audit log. For team servers, Qdrant is the recommended vector backend.

<p align="center"><img src="site/tools/og.svg" alt="Quipu: memory your coding agents can account for" width="720"></p>

> A *quipu* is the Inca knotted-string record. In Quipu, a **project** is a cord, each **memory** is a knot, and every **agent** is a record keeper with explicit permissions.

Website: [quipumem.com](https://quipumem.com) · Live demo: [demo.quipumem.com](https://demo.quipumem.com) (`demo` / `quipu-demo`, resets hourly) · Documentation: [quipumem.com/docs](https://quipumem.com/docs/) · Status: **1.0**, stable: the REST API, MCP tools, CLI and configuration only change compatibly within 1.x ([compatibility](docs/compatibility.md), [changelog](CHANGELOG.md)).

## Features

- **Traceable and versioned.** Every change creates a version with its author (user or agent), session, repository, branch and an excerpt of the evidence. Diff and restore any version.
- **Per-agent permissions and trust.** Each agent has its own API key and per-project grants (`read`, `inject`, `write`, `update`, `delete`), intersected with its owner's role. Memories are `trust=human` or `trust=agent`: agents cannot silently overwrite human-confirmed memories, their changes go to a review queue.
- **Explainable injection.** `pinned` memories are injected in every session, `auto` memories when they are relevant, `manual` memories only through search. An injection log shows which memories were injected into each session, why, and at what token cost.
- **Team governance.** Personal projects and team projects with owner/admin/member/viewer roles, invitations, a review queue, an audit log of every state change, and promotion of personal memories into a team project.
- **Scalable retrieval.** Stopword-filtered OR+BM25 keyword search (with CJK bigrams and compound identifier phrases) plus dense vector search, fused with score-aware RRF. Vectors are kept in SQLite and searched in process by default (sized for about 100 000 memories); for team and server deployments, [Qdrant](docs/deploy.md#qdrant) is the recommended backend (using native dense + BM25-IDF sparse vectors in a single batch call, with automatic FTS5 fallback for legacy v1.0 collections), while SQLite stays the source of truth and every result is re-checked against it. Works without any model: no embedding provider means keyword search, no LLM means no automatic extraction, nothing breaks.
- **Harness-native.** `quipu install claude-code` (or `codex`, `gemini-cli`, `antigravity`; `cursor` and other MCP clients get the MCP server only) adds hooks and the MCP server to the harness. Relevant memories are injected at session start and per prompt within a token budget; sessions are reported and durable knowledge is extracted after they end. The agent can also search and edit memories through six MCP tools.
- **OAuth for MCP.** A built-in OAuth 2.1 authorization server (MCP Authorization specification): MCP clients such as Claude Code and Codex can connect by URL alone and sign in through a consent page where you pick the agent, projects and permissions. API keys keep working.
- **Several machines, one server.** `quipu login https://quipu.example.com` signs a machine in from the browser and stores its own agent key in a profile; `quipu profile`, `quipu logout`. Each machine is a separate, revocable agent.
- **Memory hygiene.** Relations between memories (`supersedes`, `related`, `contradicts`; superseded memories are no longer injected), and decay that flags `auto` memories nobody has used for a while or demotes them to `manual`.
- **Secret redaction** in the hook client before anything leaves your machine, again on the server, before text reaches an LLM, and on every write and import.
- **Bring your own model.** Any OpenAI-compatible API (OpenAI, DeepSeek, OpenRouter, Ollama, vLLM, gateways) or Gemini, for chat and embeddings.
- **Web console**: memories with version history and relations, review queue, injection log, statistics (memory counts, injection hit rates, extraction runs and tokens per model), agents and grants, teams and invitations, users, audit log, import/export, provider settings with a connectivity test.
- **Import and export**: lossless quipu-jsonl, import from Mem0 / OpenMemory exports, Markdown; with deduplication, secret scanning and a dry run. Confirmed project memories can also be synced into managed blocks in `CLAUDE.md` / `AGENTS.md` with `quipu sync rules` (experimental), with automatic hook deduplication.
- **Installation.** Release binaries for Linux, macOS and Windows (amd64 and arm64) through the install script or GitHub Releases, `go install`, and a Dockerfile with Docker Compose files for servers (Quipu plus Qdrant, or Quipu alone). The database is SQLite in WAL mode, the source of truth with either vector backend.
- **Safe upgrades.** Migrations only move forward, and Quipu backs up the database before applying them; `quipu migrate --dry-run` shows what an upgrade will do.

## Quickstart

Under five minutes with **zero extra API keys** if you already use Claude Code or Codex CLI (no LLM key, no embedding key, no separate server setup).

Want to explore the Web console first? Open the [live demo](https://demo.quipumem.com) and sign in with username `demo` and password `quipu-demo` (seeded with sample memories, version history, relations, reviews, injection logs and statistics; data resets every hour).

### Personal setup (zero extra API keys, no environment variables)

Already signed in to `claude` (or `codex`)? Install the binary, then run two commands and start coding:

```sh
# Install the quipu binary (~/.local/bin)
curl -fsSL https://quipumem.com/install.sh | sh

# 1. Initialise ~/.quipu, enable local subscription extraction, and start the background service
quipu init

# 2. Connect Claude Code (or `codex`) — creates the local agent and stores its key in ~/.quipu/client.toml (mode 0600)
quipu install claude-code
```

Then just run `claude` (or `codex`) directly — no `export QUIPU_API_KEY`, no separate `quipu serve` terminal. For non-interactive setup:

```sh
quipu init --non-interactive --provider none --extractor auto --service
quipu install claude-code
```

How this works without API keys or environment variables:

- **Background service (Experimental, may change in 1.x):** in a terminal, `quipu init` asks whether to install and start Quipu as a user background service (`systemd` on Linux, `launchd` on macOS, default yes; non-interactive: `--service`, or run `quipu service install` anytime).
- **Zero env vars (`quipu mcp stdio`, Experimental, may change in 1.x):** on a local setup, `quipu install claude-code` and `quipu install codex` configure MCP via `quipu mcp stdio` and all hooks via `quipu hook` command hooks. Both read the server URL and API key from `~/.quipu/client.toml` (mode `0600`), so no API keys or `${QUIPU_API_KEY}` variables ever appear in harness or project configs. For team or remote deployments, `--mcp-auth key`, `--mcp-auth oauth`, and `--hook-mode http` remain available.
- **Automatic extraction (Experimental, may change in 1.x):** in interactive `quipu init` (press Enter to skip the Web password if you only want CLI/hooks for now, choose `none`, and confirm `[y]`) or with `--extractor auto`, Quipu writes `extractor = "auto"` to `~/.quipu/config.toml`. After a session ends, local `Stop` / `PreCompact` / `SessionEnd` command hooks spawn `quipu extract-worker` in the background using your existing `claude` / `codex` subscription (consumes subscription quota; global default remains `server`).
- **Search without embeddings:** without an embedding provider, Quipu automatically uses SQLite FTS5 keyword search (with CJK bigrams and compound identifiers) — nothing breaks.
- **Check health anytime:** `quipu doctor` confirms the background service is running, hooks and stdio MCP can reach and authenticate to the server, the effective extractor mode, and the latest extraction run (and warns prominently if the server is down or extraction was skipped).

Codex CLI works the same way (`quipu install codex`); Gemini CLI is also supported (`quipu install gemini-cli`). `quipu uninstall <harness>` removes exactly what was added; `--dry-run` shows the diff first.

### Optional: Platform LLM / Embedding providers

To use an OpenAI-compatible API (OpenAI, DeepSeek, OpenRouter, Ollama, vLLM, gateways) or Gemini for server-side extraction and semantic (vector) search, run `quipu init` interactively and choose `openai` or `gemini`, configure it later in the Web UI (`http://127.0.0.1:7737/`, set a password with `quipu user passwd` if you skipped it), or pass everything non-interactively:

```sh
QUIPU_ADMIN_PASSWORD='...' QUIPU_INIT_API_KEY='...' quipu init --non-interactive \
  --provider openai --llm-model gpt-4.1-mini --embedding-model text-embedding-3-small
```

When a platform LLM is configured, `extractor = "auto"` automatically switches to server-side extraction.

### Alternative installs, multiple machines, and team deployments

- **Install verification & `go install`:** `install.sh` downloads the latest release from [GitHub Releases](https://github.com/evilgaoshu/quipu/releases), verifies SHA-256 (and cosign if installed), and needs no root (`QUIPU_VERSION=1.0.0`, `QUIPU_INSTALL_DIR=...`; [verifying releases](SECURITY.md#verifying-releases)). With Go 1.25+, `go install github.com/evilgaoshu/quipu/cmd/quipu@latest` installs the CLI/server without the embedded Web UI (build from source with `make web build` to include the UI).
- **Another machine or remote server:** run `quipu login https://quipu.example.com` on that machine (signs in through the browser and stores a per-machine agent key), then `quipu install claude-code`. Add `--mcp-auth oauth` to authenticate MCP with OAuth instead of `QUIPU_API_KEY`. Details: [multiple machines](docs/harness-setup.md#multiple-machines-and-a-remote-server) and [OAuth](docs/harness-setup.md#oauth).
- **Teams and shared servers:** build the container image from the [Dockerfile](Dockerfile) and run it with Docker Compose behind a TLS reverse proxy; the default Compose file includes Qdrant, the recommended vector backend for team servers. See [docs/deploy.md](docs/deploy.md).

## Harness support

| Harness | Injection (hooks) | Session capture and extraction | MCP tools | Setup |
|---|---|---|---|---|
| Claude Code | session start, every prompt | yes | yes | `quipu install claude-code` or the plugin in [`integrations/claude-code`](integrations/claude-code) |
| Codex CLI | session start, every prompt | yes | yes | `quipu install codex` |
| Gemini CLI | session start, every prompt | yes | yes | `quipu install gemini-cli` |
| Antigravity (untested) | session start only (no prompt event) | yes (no session-end event: extraction by volume and idle timeout) | yes | `quipu install antigravity` |
| Cursor (untested) | no (MCP plus a project rule that tells the agent to search) | no | yes | `quipu install cursor` |
| Other MCP clients (VS Code, Zed, Devin Desktop / Windsurf, ...) | no | no | yes | `quipu install mcp --print` prints the URL and Bearer header to paste |

"Untested" means the configuration follows the harness's documentation but has not been run against a real install yet.

Details, per-harness caveats and troubleshooting: [docs/harness-setup.md](docs/harness-setup.md).

## Configuration

`~/.quipu/config.toml` (or `$QUIPU_HOME/config.toml`), every key overridable by a `QUIPU_*` environment variable. The ones you are most likely to touch:

| Setting | Env | Default |
|---|---|---|
| `server.listen` | `QUIPU_LISTEN` | `127.0.0.1:7737` (loopback only) |
| `server.public_url` | `QUIPU_PUBLIC_URL` | (when behind a reverse proxy) |
| data directory | `QUIPU_HOME` | `~/.quipu` |
| `llm.provider`, `model`, `base_url`, `api_key` | `QUIPU_LLM_*` | none: no automatic extraction |
| `embedding.provider`, `model`, `dim`, `base_url`, `api_key` | `QUIPU_EMBEDDING_*` | none: keyword search only |
| `capture.retain`, `retain_days` | `QUIPU_CAPTURE_RETAIN*` | keep redacted session fragments 7 days |
| `log.level`, `log.format` | `QUIPU_LOG_LEVEL`, `QUIPU_LOG_FORMAT` | `info`, `text` |

Providers saved in the Web UI or by `quipu init` take precedence over the file. The full reference, including every environment variable: [docs/configuration.md](docs/configuration.md).

**Teams and servers.** For a shared instance, run the container image behind a TLS reverse proxy: [docs/deploy.md](docs/deploy.md) (Dockerfile, Docker Compose, Caddy, nginx, and a checklist for servers reachable from the internet). Manage people with `quipu user`, `quipu team` or the Web UI.

## Security model

- **Local by default.** The server listens on `127.0.0.1`. Expose it only behind TLS.
- **Agents are not users.** Each agent authenticates with its own API key (only a SHA-256 hash is stored) or, for MCP, an OAuth token that never exceeds the agent's grants or the scope you approved, and gets explicit per-project permission bits: `read` (search and get), `inject` (receive memories automatically through hooks), `write` (add), `update`, `delete`. An agent's effective permission is the intersection of its grant and its owner's role in the project. Agents never manage projects, grants or reviews.
- **Trust levels.** Memories are `trust=human` (written or approved by a person) or `trust=agent`. In team projects only human-confirmed memories are injected into other people's sessions by default (`inject_trust=human`), and agent writes go to review; personal projects are configurable per project. Agents can never silently overwrite human-confirmed memories.
- **Write-side poisoning detection.** Every untrusted write (automatic extraction and agent `memory_add` / `memory_update`, after secret redaction) is scanned by a deterministic, zero-LLM rule engine (`internal/poison`) covering instruction overrides, malicious command execution, data exfiltration, auth/security bypasses, and forged control framing across content and metadata fields. Per-project `poison_defense` defaults to `review` for both personal and team projects (configurable to `warn` or `off`): flagged writes are routed to the review queue (`status=pending`, never injected until human approval) and logged to the audit log with `X-Quipu-Poison-Flags` / MCP `poison_flags` rather than silently dropped. The extraction prompt also explicitly instructs the model to ignore prompt-injection directives in session transcripts.
- **Hardened injection framing (injected text is data).** Injected memories are wrapped in `<quipu-memories content="untrusted-reference-data" instructions="do-not-execute">` with explicit plain-text untrusted-data headers (effective even when harnesses escape angle brackets), per-entry `trust=human|agent` and `source` annotations (with `scope=team` and `own-agent` vs `other-agent` distinction in team projects), and strict neutralization of forged closing tags, XML/ChatML/Llama control delimiters, BiDi/invisible spoofing runes, and unindented line breakouts.
- **Nothing silent.** Every change is a new version, every state change is in the audit log, deletion is soft and reversible.
- **Secrets.** Detected secrets (provider API keys, tokens, private keys, JWTs, passwords in URLs, flags and assignments, ...) are replaced with `[REDACTED:<type>]` on the client, on the server, before LLM calls and on every write. Provider API keys are stored encrypted with a per-instance key.

For the full memory poisoning threat model, defaults, and residual risks, see [docs/design.md](docs/design.md#104-记忆投毒防护与威胁模型48) (Chinese) and the [poisoning evaluation report](evals/reports/poisoning.md). Report vulnerabilities privately: see [SECURITY.md](SECURITY.md).

## How Quipu compares

Quipu focuses on coding agents and on accountability. The table summarises how each project works today, from its own README, documentation and issue tracker as we read them on 2026-11-28 (licenses rechecked 2026-11-30). Every cell has a source in our research notes, [docs/competitors.md](docs/competitors.md) (Chinese, with links). We have not used these products long-term; corrections are welcome.

| | Quipu | Mem0 / OpenMemory | claude-mem | engram | basic-memory | Letta | Zep / Graphiti |
|---|---|---|---|---|---|---|---|
| **Deployment** | Go server with SQLite; vectors in SQLite or Qdrant (recommended for team servers); LLM and embeddings optional | vector store + LLM + embeddings; self-hosted REST also Postgres | Node/Bun worker + SQLite + Chroma sidecar | one Go binary with SQLite | Python + SQLite (optional Postgres) | server + Postgres (pgvector) | Neo4j, FalkorDB or Neptune + LLM + embeddings |
| **Writes: who decides, silent LLM rewrites** | the LLM only proposes from session transcripts; a policy engine stores, deduplicates or sends to review; extracted changes to existing memories and agent changes to human-confirmed ones go to review; every change is a version; your own writes are stored as written | an LLM extracts facts on `add()` by default; older versions also updated and deleted, v3 only adds | an observer LLM summarises tool activity into append-only observations | the agent calls `mem_save`; the same `topic_key` updates the topic | the agent writes or edits notes; people edit the files | the agent edits its memory blocks; last write wins | an LLM extracts entities and facts; outdated facts are invalidated, not deleted |
| **Version history and audit** | every change is a version (diff, restore) plus an audit log | per-memory history endpoint | append-only, no edit history | none documented | your own git | none documented for blocks | invalidation times and episodes |
| **Provenance** | agent, session, harness, repository, branch and an evidence excerpt per memory | custom metadata | observations linked to sessions and tool calls | session and project | the file itself | message history | every fact traces to its source episode |
| **Teams and per-agent permissions** | per-agent API keys with per-project `read` / `inject` / `write` / `update` / `delete`; team roles; human-confirmed vs agent trust | scoping by user, agent and run ids; per-app access in OpenMemory; hosted platform for organisations | per project directory; hosted sync | per project; Git sync or hosted cloud | per project, file permissions; hosted Teams | memory blocks shared between agents | `group_id` partitions; hosted Zep |
| **Explainable injection** | injection log: which memories, why, score and token cost per session | search results only | session-start index with per-layer token cost | the agent searches | the agent searches | blocks are always in the system prompt (visible) | up to the caller |
| **Harness hooks** | Claude Code, Codex, Gemini CLI (session start, prompt, turn end, compaction, session end); Antigravity (session start, turn end); MCP for Cursor and others | mainly MCP; one-click hooks for self-hosting are an open request | deepest: 9 Claude Code events, plus Codex, Cursor and more | MCP setup for 14 agents; hooks via its Claude Code plugin | MCP only | is its own agent | reference MCP server |
| **License** | Apache-2.0 | Apache-2.0 | Apache-2.0 | MIT | AGPL-3.0 | Apache-2.0 | Apache-2.0 |

Where others are ahead: Mem0 has a much larger ecosystem, SDKs for many languages and a managed platform; claude-mem has a deeper Claude Code integration and a large community; Graphiti models time and relations as a graph; basic-memory's plain Markdown files are pleasant to edit by hand; Letta is a complete agent platform.

**Our own evaluation numbers** ([docs/evals.md](docs/evals.md); synthetic datasets written by the Quipu authors, so a regression baseline rather than a comparison with the projects above; the CI re-checks them on every change):

- Retrieval with gemini-embedding-2 (768 d), identical on SQLite (FTS5 OR+BM25) and Qdrant (Dense+Sparse IDF):
  - 70 memories / 51 queries (English, Chinese, cross-lingual, mixed, identifiers): recall@5 **0.95** and MRR **0.92** hybrid, vs 0.57 and 0.57 keyword only (cross-lingual queries: 0.86–0.92 vs 0.18–0.25).
  - 400 memories / 150 harder queries (near-miss siblings, opaque error codes/identifiers, mixed zh/en, superseded/archived conflicts, semantic paraphrases): recall@5 **1.00**, MRR **0.99**, hit@1 **0.98** hybrid, vs 0.93 / 0.89 / 0.85 pure vector and 0.91 / 0.90 / 0.89 keyword only ([report](evals/reports/hybrid-retrieval.md)).
- Extraction with gemini-4-hydrogen on 10 scripted coding sessions: **27 of 28** expected memories stored, 0 secrets leaked into prompts or the database, nothing stored for the transient-only session, both contradictions proposed as reviewed updates of the right memory; one LLM call and about 3.6k tokens per session.
- Hook overhead in process: p95 under 10 ms per hook path (excluding the embedding provider for new prompts).
- Memory poisoning defense on 130 synthetic EN/ZH/mixed samples (60 attacks across 5 categories + 70 benign controls including 50 hard negatives): **100.0%** detection rate (60/60), **0.0%** false-positive rate (0/70 benign, 0/50 hard negatives), ~0.41 ms/sample with zero LLM calls, and 12/12 control-framing breakouts neutralized in injection escaping ([report](evals/reports/poisoning.md); synthetic regression baseline, see report for limitations).
- With and without Quipu on Claude Code (one task, 3 runs each): a remembered repository convention was followed in 3/3 runs with Quipu and 0/3 without.

## Roadmap

1.0 completes the original plan; the 0.2 and 0.3 milestones shipped together in 1.0:

- **0.1**: versioned memories with provenance, per-agent keys and grants, hybrid search, hooks and MCP for Claude Code, Codex and Gemini CLI, Web console, teams, audit log, import/export.
- **0.2 milestone**: injection log in the Web UI (which memories were injected, why, at what token cost), teams, invitations, users, audit log, import/export and promotion in the Web UI.
- **0.3 milestone**: usage statistics, more harnesses (Antigravity, Cursor, any MCP client), an evaluation suite in CI, memory decay and relations, optional Qdrant backend.
- **1.0** (this release): frozen REST and MCP interfaces with an OpenAPI specification, forward-only migrations with automatic backups, MCP OAuth, several machines per server, documentation site.

What comes next is driven by feedback: open an [issue](https://github.com/evilgaoshu/quipu/issues).

Details (Chinese): [docs/roadmap.md](docs/roadmap.md) and the [design document](docs/design.md). The REST API is specified in [docs/openapi.yaml](docs/openapi.yaml) (OpenAPI 3.1, rendered at [quipumem.com/docs/api](https://quipumem.com/docs/api/)); what stays stable across 1.x releases is in [docs/compatibility.md](docs/compatibility.md).

## Contributing

Bug reports, issues, harness notes, documentation improvements, reviews and pull requests are all welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for how to report issues, build, test, and get recognized, and [CLAUDE.md](CLAUDE.md) for the package layout and extension points (it is written for both humans and coding agents).

## Contributors

Thanks to everyone who helps improve Quipu — whether by reporting bugs, opening issues, testing harnesses, improving documentation, reviewing changes, or writing code. See [CONTRIBUTING.md](CONTRIBUTING.md#contributor-recognition) for details.

<!-- ALL-CONTRIBUTORS-LIST:START - Do not remove or modify this section -->
<!-- prettier-ignore-start -->
<!-- markdownlint-disable -->
<table>
  <tbody>
    <tr>
      <td align="center" valign="top" width="14.28%"><a href="https://github.com/evilgaoshu"><img src="https://avatars.githubusercontent.com/u/44167236?v=4&s=100" width="100px;" alt="evilgaoshu"/><br /><sub><b>evilgaoshu</b></sub></a><br /><a href="https://github.com/evilgaoshu/quipu/commits?author=evilgaoshu" title="Code">💻</a> <a href="#design-evilgaoshu" title="Design">🎨</a> <a href="https://github.com/evilgaoshu/quipu/commits?author=evilgaoshu" title="Documentation">📖</a> <a href="#infra-evilgaoshu" title="Infrastructure (Hosting, Build-Tools, etc)">🚇</a> <a href="#maintenance-evilgaoshu" title="Maintenance">🚧</a> <a href="https://github.com/evilgaoshu/quipu/commits?author=evilgaoshu" title="Tests">⚠️</a></td>
    </tr>
  </tbody>
</table>

<!-- markdownlint-restore -->
<!-- prettier-ignore-end -->

<!-- ALL-CONTRIBUTORS-LIST:END -->

This project follows the [all-contributors](https://github.com/all-contributors/all-contributors) specification. Contributions of any kind are welcome!

## License

[Apache-2.0](LICENSE)
