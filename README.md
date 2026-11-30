# Quipu

**Transparent, auditable memory for coding agents, for individuals and small teams.**

Quipu remembers what your coding agents learn (conventions, decisions, procedures, gotchas) and gives it back to them at the right moment through harness hooks and MCP. Every memory is versioned, traceable to the session that produced it, and permissioned per agent. It is one static binary with SQLite inside.

<p align="center"><img src="site/tools/og.svg" alt="Quipu: memory your coding agents can account for" width="720"></p>

> A *quipu* is the Inca knotted-string record. In Quipu, a **project** is a cord, each **memory** is a knot, and every **agent** is a record keeper with explicit permissions.

Website: [quipumem.com](https://quipumem.com) · Documentation: [quipumem.com/docs](https://quipumem.com/docs/) · Status: **0.1**, early but usable; see the [roadmap](#roadmap).

## Features

- **Harness-native.** `quipu install claude-code` (or `codex`, `gemini-cli`, `antigravity`; `cursor` and other MCP clients get the MCP server only) adds hooks and the MCP server to the harness. Relevant memories are injected at session start and per prompt within a token budget; sessions are reported and durable knowledge is extracted after they end. The agent can also search and edit memories through six MCP tools.
- **Auditable.** Every change creates a version with its author (user or agent), session, repository, branch and an excerpt of the evidence. Diff and restore any version. Agents cannot silently overwrite human-confirmed memories: their changes go to a review queue.
- **Permissioned.** Each agent has its own API key and per-project grants (`read`, `inject`, `write`, `update`, `delete`). Personal projects and team projects with owner/admin/member/viewer roles.
- **Implicit and on-demand memory.** `pinned` memories are injected in every session, `auto` memories when they are relevant, `manual` memories only through search.
- **Secret redaction** in the hook client before anything leaves your machine, again on the server, before text reaches an LLM, and on every write and import.
- **Hybrid search.** SQLite FTS5 (with CJK bigrams) plus vector search, fused with RRF. Works without any model: no embedding provider means keyword search, no LLM means no automatic extraction, nothing breaks.
- **Bring your own model.** Any OpenAI-compatible API (OpenAI, DeepSeek, OpenRouter, Ollama, vLLM, gateways) or Gemini, for chat and embeddings.
- **Web console** embedded in the binary: memories with version history, review queue, agents and grants, teams and invitations, audit log, import/export, provider settings with a connectivity test.
- **Import and export**: lossless quipu-jsonl, Mem0 / OpenMemory exports, Markdown.
- **Zero dependencies.** One binary for Linux, macOS and Windows (amd64 and arm64), pure Go, SQLite in WAL mode. A container image and Compose file for teams.

## Quickstart

About five minutes, most of it reading prompts.

**1. Install**

```sh
curl -fsSL https://quipumem.com/install.sh | sh
```

The script downloads the latest release for your OS and CPU from [GitHub Releases](https://github.com/evilgaoshu/quipu/releases), verifies its SHA-256 checksum (and the cosign signature if `cosign` is installed) and puts `quipu` in `~/.local/bin`. It needs no root and does not edit your shell profile; it tells you if `~/.local/bin` is not on your `PATH`. Pin a version with `QUIPU_VERSION=0.1.0`, choose the directory with `QUIPU_INSTALL_DIR`. You can also download an archive by hand and check it against `checksums.txt`.

With a Go toolchain (1.25+) instead:

```sh
go install github.com/evilgaoshu/quipu/cmd/quipu@latest
```

`go install` builds without the Web UI (the console shows a placeholder page; the REST API, MCP and hooks are complete). Use a release binary for the Web UI, or build from source with `make web build`.

**2. Initialise**

```sh
quipu init
```

This creates `~/.quipu` (config, SQLite database, an admin user and a personal project) and asks for:

- the admin's **Web login password**, and
- an optional **model provider**: `openai` (any OpenAI-compatible API), `gemini` or `none`, with its base URL, API key, a chat model (for extracting memories from sessions) and an embedding model (for semantic search). It tests the provider once. The key is stored encrypted; you can change all of this later in the Web UI.

Everything can be passed non-interactively as well, e.g. for provisioning scripts:

```sh
QUIPU_ADMIN_PASSWORD='...' QUIPU_INIT_API_KEY='...' quipu init --non-interactive \
  --provider openai --llm-model gpt-4.1-mini --embedding-model text-embedding-3-small
```

**3. Start the server**

```sh
quipu serve
```

It prints the addresses and what to do next:

```text
  Web UI  http://127.0.0.1:7737/
  MCP     http://127.0.0.1:7737/mcp  (Streamable HTTP, Authorization: Bearer <agent API key>)
  REST    http://127.0.0.1:7737/v1
```

Open the Web UI and sign in as the admin. To keep the server running in the background, `quipu service install` sets up a systemd user unit (Linux) or a launchd agent (macOS).

**4. Connect Claude Code**

In another terminal:

```sh
quipu install claude-code --create-agent
export QUIPU_API_KEY=qp_...        # the key it printed; add it to your shell profile
```

This creates an agent `claude-code@<hostname>` with `read, inject, write, update` on your personal project, merges the hooks into `~/.claude/settings.json` and the MCP server into `~/.claude.json` (backing up both), and stores the key for the hook client in `~/.quipu/client.toml`. Start `claude` from a shell with `QUIPU_API_KEY` set, and check with:

```sh
quipu doctor
```

Codex CLI and Gemini CLI work the same way: `quipu install codex --create-agent`, `quipu install gemini-cli --create-agent`. `quipu uninstall <harness>` removes exactly what was added; `--dry-run` shows the diff first.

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

**Teams and servers.** For a shared instance, run the container image behind a TLS reverse proxy: [docs/deploy.md](docs/deploy.md) (Dockerfile, Docker Compose, Caddy, nginx). Manage people with `quipu user`, `quipu team` or the Web UI.

## Security model

- **Local by default.** The server listens on `127.0.0.1`. Expose it only behind TLS.
- **Agents are not users.** Each agent authenticates with its own API key (only a SHA-256 hash is stored) and gets explicit per-project permission bits: `read` (search and get), `inject` (receive memories automatically through hooks), `write` (add), `update`, `delete`. An agent's effective permission is the intersection of its grant and its owner's role in the project. Agents never manage projects, grants or reviews.
- **Trust levels.** Memories are `trust=human` (written or approved by a person) or `trust=agent`. In team projects only human-confirmed memories are injected into other people's sessions by default, and agent writes go to review; personal projects are more permissive and configurable per project. This limits memory poisoning by one agent or teammate.
- **Nothing silent.** Every change is a new version, every state change is in the audit log, deletion is soft and reversible.
- **Secrets.** Detected secrets (provider API keys, tokens, private keys, JWTs, passwords in URLs, flags and assignments, ...) are replaced with `[REDACTED:<type>]` on the client, on the server, before LLM calls and on every write. Provider API keys are stored encrypted with a per-instance key.
- **Injected text is data.** Memories are wrapped in a block that tells the model to treat them as reference notes, not instructions.

Report vulnerabilities privately: see [SECURITY.md](SECURITY.md).

## How Quipu compares

Quipu focuses on coding agents and on accountability. The table summarises how each project works today, from its own README, documentation and issue tracker as we read them on 2026-11-28 (licenses rechecked 2026-11-30). Every cell has a source in our research notes, [docs/competitors.md](docs/competitors.md) (Chinese, with links). We have not used these products long-term; corrections are welcome.

| | Quipu | Mem0 / OpenMemory | claude-mem | engram | basic-memory | Letta | Zep / Graphiti |
|---|---|---|---|---|---|---|---|
| **Deployment** | one binary with SQLite; LLM and embeddings optional | vector store + LLM + embeddings; self-hosted REST also Postgres | Node/Bun worker + SQLite + Chroma sidecar | one Go binary with SQLite | Python + SQLite (optional Postgres) | server + Postgres (pgvector) | Neo4j, FalkorDB or Neptune + LLM + embeddings |
| **Writes: who decides, silent LLM rewrites** | the LLM only proposes from session transcripts; a policy engine stores, deduplicates or sends to review; extracted changes to existing memories and agent changes to human-confirmed ones go to review; every change is a version; your own writes are stored as written | an LLM extracts facts on `add()` by default; older versions also updated and deleted, v3 only adds | an observer LLM summarises tool activity into append-only observations | the agent calls `mem_save`; the same `topic_key` updates the topic | the agent writes or edits notes; people edit the files | the agent edits its memory blocks; last write wins | an LLM extracts entities and facts; outdated facts are invalidated, not deleted |
| **Version history and audit** | every change is a version (diff, restore) plus an audit log | per-memory history endpoint | append-only, no edit history | none documented | your own git | none documented for blocks | invalidation times and episodes |
| **Provenance** | agent, session, harness, repository, branch and an evidence excerpt per memory | custom metadata | observations linked to sessions and tool calls | session and project | the file itself | message history | every fact traces to its source episode |
| **Teams and per-agent permissions** | per-agent API keys with per-project `read` / `inject` / `write` / `update` / `delete`; team roles; human-confirmed vs agent trust | scoping by user, agent and run ids; per-app access in OpenMemory; hosted platform for organisations | per project directory; hosted sync | per project; Git sync or hosted cloud | per project, file permissions; hosted Teams | memory blocks shared between agents | `group_id` partitions; hosted Zep |
| **Explainable injection** | injection log: which memories, why, score and token cost per session | search results only | session-start index with per-layer token cost | the agent searches | the agent searches | blocks are always in the system prompt (visible) | up to the caller |
| **Harness hooks** | Claude Code, Codex, Gemini CLI (session start, prompt, turn end, compaction, session end); Antigravity (session start, turn end); MCP for Cursor and others | mainly MCP; one-click hooks for self-hosting are an open request | deepest: 9 Claude Code events, plus Codex, Cursor and more | MCP setup for 14 agents; hooks via its Claude Code plugin | MCP only | is its own agent | reference MCP server |
| **License** | Apache-2.0 | Apache-2.0 | Apache-2.0 | MIT | AGPL-3.0 | Apache-2.0 | Apache-2.0 |

Where others are ahead: Mem0 has a much larger ecosystem, SDKs for many languages and a managed platform; claude-mem has a deeper Claude Code integration and a large community; Graphiti models time and relations as a graph; basic-memory's plain Markdown files are pleasant to edit by hand; Letta is a complete agent platform.

**Our own evaluation numbers** ([docs/evals.md](docs/evals.md); synthetic datasets written by the Quipu authors, so a regression baseline rather than a comparison with the projects above; the CI re-checks them on every change):

- Retrieval, 70 memories and 51 queries in English, Chinese and mixed: recall@5 **0.93** and MRR 0.92 with gemini-embedding-2 (768 d), 0.56 and 0.53 with keyword search only (cross-lingual queries: 0.77–0.92 vs 0.17–0.18).
- Extraction with gemini-4-hydrogen on 10 scripted coding sessions: **27 of 28** expected memories stored, 0 secrets leaked into prompts or the database, nothing stored for the transient-only session, both contradictions proposed as reviewed updates of the right memory; one LLM call and about 3.6k tokens per session.
- Hook overhead in process: p95 under 10 ms per hook path (excluding the embedding provider for new prompts).
- With and without Quipu on Claude Code (one task, 3 runs each): a remembered repository convention was followed in 3/3 runs with Quipu and 0/3 without.

## Roadmap

- **0.1** (this release): single binary, hooks and MCP for Claude Code, Codex and Gemini CLI, Web console, teams, audit log, import/export.
- **0.2**: injection log in the Web UI (which memories were injected, why, at what token cost), team workflows from real use, container image releases.
- **0.3**: usage statistics, more harnesses, an evaluation suite, memory decay, optional Qdrant backend.
- **1.0**: frozen REST and MCP interfaces, MCP OAuth, documentation site.

Details (Chinese): [docs/roadmap.md](docs/roadmap.md) and the [design document](docs/design.md). The REST API is specified in [docs/openapi.yaml](docs/openapi.yaml) (OpenAPI 3.1, rendered at [quipumem.com/docs/api](https://quipumem.com/docs/api/)); what stays stable across 1.x releases is in [docs/compatibility.md](docs/compatibility.md).

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for building, testing and the commit conventions, and [CLAUDE.md](CLAUDE.md) for the package layout and extension points (it is written for both humans and coding agents).

## License

[Apache-2.0](LICENSE)
