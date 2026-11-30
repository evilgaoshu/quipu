# Quipu

**Transparent, auditable memory for coding agents, for individuals and small teams.**

Quipu remembers what your coding agents learn (conventions, decisions, procedures, gotchas) and gives it back to them at the right moment through harness hooks and MCP. Every memory is versioned, traceable to the session that produced it, and permissioned per agent. It is one static binary with SQLite inside.

<p align="center"><img src="site/tools/og.svg" alt="Quipu: memory your coding agents can account for" width="720"></p>

> A *quipu* is the Inca knotted-string record. In Quipu, a **project** is a cord, each **memory** is a knot, and every **agent** is a record keeper with explicit permissions.

Website: [quipumem.com](https://quipumem.com) · Status: **0.1**, early but usable; see the [roadmap](#roadmap).

## Features

- **Harness-native.** `quipu install claude-code` (or `codex`, `gemini-cli`) adds hooks and the MCP server to the harness. Relevant memories are injected at session start and per prompt within a token budget; sessions are reported and durable knowledge is extracted after they end. The agent can also search and edit memories through six MCP tools.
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
| Other MCP clients | no | no | yes | point them at `/mcp` with `Authorization: Bearer <key>` |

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

## How it compares

Quipu focuses on coding agents and on accountability. Compared with general-purpose memory layers such as Mem0 / OpenMemory, the main differences are: memories are versioned and changes by agents can be reviewed instead of being applied by the extraction model directly; every memory carries its provenance (session, repository, branch, excerpt); access is granted per agent and per project; injection is driven by harness hooks with explicit token budgets rather than left to the model's decision to search; and it runs as a single binary without an external vector database. Mem0 offers a larger ecosystem, SDKs for many languages and a managed platform, and tools such as claude-mem have deeper single-harness integrations today. Our research notes (Chinese): [docs/competitors.md](docs/competitors.md).

## Roadmap

- **0.1** (this release): single binary, hooks and MCP for Claude Code, Codex and Gemini CLI, Web console, teams, audit log, import/export.
- **0.2**: injection log in the Web UI (which memories were injected, why, at what token cost), team workflows from real use, container image releases.
- **0.3**: usage statistics, more harnesses, an evaluation suite, memory decay, optional Qdrant backend.
- **1.0**: frozen REST and MCP interfaces, MCP OAuth, documentation site.

Details (Chinese): [docs/roadmap.md](docs/roadmap.md) and the [design document](docs/design.md). The REST API is documented in [docs/api.md](docs/api.md).

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for building, testing and the commit conventions, and [CLAUDE.md](CLAUDE.md) for the package layout and extension points (it is written for both humans and coding agents).

## License

[Apache-2.0](LICENSE)
