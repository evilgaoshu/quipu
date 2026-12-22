<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="site/public/assets/logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="site/public/assets/logo-light.svg">
  <img alt="Quipu" src="site/public/assets/logo-light.svg" width="320">
</picture>

<h3>Transparent, auditable memory for AI agents — for individuals and small teams.</h3>

<p>
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p>
  <a href="https://github.com/evilgaoshu/quipu/releases"><img src="https://img.shields.io/github/v/release/evilgaoshu/quipu?style=flat-square&color=111111&label=release" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-28529A?style=flat-square" alt="License: Apache-2.0"></a>
  <a href="https://demo.quipumem.com"><img src="https://img.shields.io/badge/live%20demo-demo.quipumem.com-C83226?style=flat-square" alt="Live Demo"></a>
  <a href="https://quipumem.com/docs/"><img src="https://img.shields.io/badge/docs-quipumem.com-4B4B52?style=flat-square" alt="Documentation"></a>
</p>

<p>
  <a href="#how-it-works">Architecture</a> ·
  <a href="#web-console">Web Console</a> ·
  <a href="#features">Features</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#harness-support">Harnesses</a> ·
  <a href="#security-model">Security</a> ·
  <a href="#how-quipu-compares">Benchmarks</a>
</p>

<br>

<img src="site/tools/og.svg" alt="Quipu: transparent, auditable memory for AI agents" width="760">

</div>

<br>

Quipu remembers what your AI agents learn (conventions, decisions, procedures, gotchas) and returns it at the right moment through harness hooks and MCP. Every memory is traceable to the session that produced it and versioned. Every agent has its own permissions, and what an agent writes is trusted less than what a person confirmed. Every injection is logged with the reason it was chosen and its token cost. Teams get roles, a review queue and an audit log. Vectors live in SQLite by default; [Qdrant](docs/deploy.md#qdrant) is an option for large instances.

> A *quipu* is the Inca knotted-string record. In Quipu, a **project** is a cord, each **memory** is a knot, and every **agent** is a record keeper with explicit permissions.

**Links:** Website [quipumem.com](https://quipumem.com) · Live demo [demo.quipumem.com](https://demo.quipumem.com) (`demo` / `quipu-demo`, resets hourly) · Documentation [quipumem.com/docs](https://quipumem.com/docs/) · Status: **1.0**, stable — the REST API, MCP tools, CLI and configuration only change compatibly within 1.x ([compatibility](docs/compatibility.md), [changelog](CHANGELOG.md)).

---

## Why Quipu?

Conventional agent memory layers tend to fail silently in real workflows. Quipu is built around the four failure modes that hurt most:

| Failure mode | How Quipu solves it |
|---|---|
| **Silent LLM rewrites** | The LLM only proposes edits from transcripts. Every change creates a new version you can diff and restore; agent edits to human-confirmed memories go to a review queue. |
| **Unknown provenance** | Every memory records its author (user or agent), session, harness, repository, branch, and a redacted evidence excerpt. |
| **Hot-path LLM cost** | Hooks only report transcript increments (`<10 ms` p95). Extraction runs asynchronously in batches — and both LLM and embeddings are optional. |
| **Opaque context injection** | An explainable injection log records exactly which memories entered the model's context, why each was selected, and how many tokens it cost. |

---

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-en-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/architecture-en-light.svg">
    <img alt="Quipu system architecture and memory lifecycle" src="docs/assets/architecture-en-light.svg" width="100%">
  </picture>
</p>

- **Read & Inject:** At session start (`SessionStart`) and per prompt (`UserPromptSubmit`), or on demand via MCP (`memory_search`), Quipu runs hybrid search (SQLite FTS5 + dense vectors via score-aware RRF), filters by per-agent grants and trust policy, wraps results in hardened `<quipu-memories>` data framing, and records the selection and token cost in the injection log.
- **Capture & Guard:** After turns or sessions end (`Stop`, `PreCompact`, `SessionEnd`), hooks redact secrets locally before anything leaves your machine. Background workers extract durable knowledge (using your existing local `claude` / `codex` subscription or a configured OpenAI-compatible / Gemini model), scan every untrusted write with a zero-LLM poisoning detector, and route protected or flagged changes to the human review queue.
- **Graceful without models:** No embedding provider means keyword search (SQLite FTS5 with CJK bigrams); no LLM means no automatic extraction — everything else keeps working cleanly.

---

## Web console

Explore the live console at [demo.quipumem.com](https://demo.quipumem.com) (sign in with `demo` / `quipu-demo`; seeded with sample data and reset hourly).

<table>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/assets/console-memories-en.png" alt="Quipu Web Console — Memories & Provenance" width="100%">
      <br>
      <sub><b>Memories &amp; Provenance</b> — Filter by kind, injection mode (<code>Pinned</code> / <code>Auto</code> / <code>Manual</code>), and trust (<code>HUMAN</code> / <code>AGENT</code>), with repo, branch, harness, and usage counts.</sub>
    </td>
    <td width="50%" valign="top">
      <img src="docs/assets/console-injection-en.png" alt="Quipu Web Console — Explainable Injection Log" width="100%">
      <br>
      <sub><b>Explainable Injection Log</b> — Inspect the token budget breakdown and see exactly why each memory was injected into a session.</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/assets/console-reviews-en.png" alt="Quipu Web Console — Human Review Queue" width="100%">
      <br>
      <sub><b>Review Queue</b> — Word-level diffs for agent-proposed edits, archives, and poisoning-flagged writes before they affect your team.</sub>
    </td>
    <td width="50%" valign="top">
      <img src="docs/assets/console-stats-en.png" alt="Quipu Web Console — Usage Statistics" width="100%">
      <br>
      <sub><b>Usage Statistics</b> — Track memory growth by kind, mode, and trust, injection hit rates, and per-model extraction token cost.</sub>
    </td>
  </tr>
</table>

---

## Features

### Accountability & Governance

- **Traceable and versioned.** Every change creates a version with its author (user or agent), session, repository, branch and an excerpt of the evidence. Diff and restore any version.
- **Per-agent permissions and trust.** Each agent has its own API key and per-project grants (`read`, `inject`, `write`, `update`, `delete`), intersected with its owner's role. Memories are `trust=human` or `trust=agent`: agents cannot silently overwrite human-confirmed memories — their changes go to a review queue.
- **Explainable injection.** `pinned` memories are injected in every session, `auto` memories when they are relevant, and `manual` memories only through search. An injection log shows which memories were injected into each session, why, and at what token cost.
- **Team governance.** Personal projects and team projects with `owner` / `admin` / `member` / `viewer` roles, invitations, a review queue, an audit log of every state change, and promotion of personal memories into a team project.
- **Memory hygiene.** Relations between memories (`supersedes`, `related`, `contradicts`; superseded memories are no longer injected), and decay that flags unused `auto` memories or demotes them to `manual`.

### Retrieval, Extraction & Safety

- **Scalable hybrid retrieval.** Stopword-filtered OR+BM25 keyword search (with CJK bigrams and compound identifier phrases) plus dense vector search, fused with score-aware RRF. Vectors are kept in SQLite and searched in process by default (sized for ~100,000 memories); beyond roughly 50,000 memories, [Qdrant](docs/deploy.md#qdrant) is an optional backend (native dense + BM25-IDF sparse vectors in a single batch call, with automatic FTS5 fallback for legacy v1.0 collections), while SQLite stays the source of truth and every result is re-checked against it. Works without any model: no embedding provider means keyword search, no LLM means no automatic extraction — nothing breaks.
- **Bring your own model.** Any OpenAI-compatible API (OpenAI, DeepSeek, OpenRouter, Ollama, vLLM, gateways) or Gemini, for chat and embeddings — or zero-key local extraction using your existing `claude` / `codex` subscription.
- **Multi-layer secret redaction.** Detected secrets are redacted in the hook client before anything leaves your machine, again on the server, before text reaches an LLM, and on every write and import.

### Harnesses, Auth & Operations

- **Harness-native.** `quipu install claude-code` (or `codex`, `gemini-cli`, `antigravity`; `cursor` and other MCP clients get the MCP server) adds hooks and the MCP server to the harness. Relevant memories are injected at session start and per prompt within a token budget; sessions are reported and durable knowledge is extracted after they end. The agent can also search and edit memories through six MCP tools.
- **OAuth 2.1 for MCP.** Built-in OAuth 2.1 authorization server (MCP Authorization specification): MCP clients such as Claude Code and Codex can connect by URL alone and sign in through a consent page where you pick the agent, projects and permissions. API keys keep working.
- **Several machines, one server.** `quipu login https://quipu.example.com` signs a machine in from the browser and stores its own agent key in a profile (`quipu profile`, `quipu logout`). Each machine is a separate, revocable agent.
- **Web console.** Memories with version history and relations, review queue, injection log, statistics (memory counts, injection hit rates, extraction runs and tokens per model), agents and grants, teams and invitations, users, audit log, import/export, and provider settings with a connectivity test.
- **Import, export & rule sync.** Lossless `quipu-jsonl`, import from Mem0 / OpenMemory exports, and Markdown — with deduplication, secret scanning and a dry run. Confirmed project memories can also be synced into managed blocks in `CLAUDE.md` / `AGENTS.md` with `quipu sync rules` (experimental), with automatic hook deduplication.
- **Installation & safe upgrades.** Release binaries for Linux, macOS and Windows (`amd64` and `arm64`) via the install script or GitHub Releases, `go install`, and a Dockerfile with Docker Compose files for servers (Quipu + Qdrant, or Quipu alone). SQLite runs in WAL mode as the source of truth; migrations only move forward with automatic pre-migration backups (`quipu migrate --dry-run`).

---

## Quickstart

Want to explore the Web console first? Open the [live demo](https://demo.quipumem.com) (`demo` / `quipu-demo`, resets hourly).

### Choose a setup (required vs. optional)

Quipu ships as a single binary with **SQLite built in** (always the source of truth) and **never syncs databases between machines**. Pick one of two recommended setups:

| Setup | Best for | Required components | Optional (add when needed) |
|---|---|---|---|
| **1. Personal local** | Single machine, fastest start, zero extra API keys | Local `quipu` binary (built-in SQLite + Web UI) + `quipu install <harness>` | Background service (`--service`), local subscription extraction (`--extractor auto`) or platform LLM, Embedding model. *Skip Docker, Qdrant, TLS proxy, OAuth, Web password.* |
| **2. Shared server** | Personal multi-machine **or** team | **1 server:** Docker Compose + TLS proxy (Caddy/nginx) + `QUIPU_PUBLIC_URL` + admin password.<br>**Clients:** `quipu` CLI + `quipu login` for Hooks + MCP *(MCP-only clients connect directly to `/mcp` — no CLI needed)* | Platform LLM (recommended for central extraction), Embedding model (recommended for semantic search), **Qdrant** (only useful with Embedding; an option beyond ~50k memories; otherwise keep vectors in SQLite), MCP OAuth, scheduled backups. |

> **Graceful degradation:** No LLM → automatic extraction is off (manual/MCP writes & search still work). No Embedding → SQLite FTS5 keyword search (CJK bigrams & identifiers). On remote client machines, **do not run `quipu init` or `quipu serve`**.

### Option 1: Personal local (zero extra API keys, no env vars)

Already signed in to `claude` (or `codex`)? Install the binary, run two commands, and start working:

```sh
# Install the quipu binary (~/.local/bin, no root)
curl -fsSL https://quipumem.com/install.sh | sh

# 1. Initialise ~/.quipu, enable local subscription extraction, and start the background service (no Web password needed on loopback)
quipu init

# 2. Connect your harness — auto-creates local agent in ~/.quipu/client.toml (mode 0600)
quipu install claude-code    # or: codex | gemini-cli | antigravity | cursor

# 3. Optional: open the local Web console anytime via a one-time loopback ticket
quipu open
```

No `export QUIPU_API_KEY`, no Web password setup on loopback, and no separate `quipu serve` terminal. For non-interactive setup (or handing off to an agent, see [`/llms.txt`](https://quipumem.com/llms.txt)):

```sh
quipu init --non-interactive --provider none --extractor auto --service
quipu install claude-code
quipu doctor
```

- **How zero-key local mode works:** when listening on loopback only (`127.0.0.1`, `::1`, or `localhost`), `quipu init` skips asking for a Web password (open the local Web UI anytime with `quipu open` via a single-use 60-second loopback ticket; before exposing the server remotely or adding users, run `quipu user passwd` and enable 2FA), installs a user background service (`systemd` / `launchd`, Experimental), and sets `extractor = "auto"` so hooks reuse your local `claude` / `codex` subscription in the background (Experimental). `quipu install claude-code|codex` configures `quipu mcp stdio` + command hooks reading `~/.quipu/client.toml` (no keys in harness or repo configs). Seed existing `CLAUDE.md` / `AGENTS.md` with `quipu bootstrap`, and remove cleanly with `quipu uninstall <harness>`.
- **Optional platform LLM / Embedding:** Configure an OpenAI-compatible API (OpenAI, DeepSeek, OpenRouter, Ollama, vLLM, gateways) or Gemini during `quipu init`, later via `quipu open`, or non-interactively (once a platform LLM is configured, `extractor = "auto"` switches to server-side extraction automatically):

```sh
QUIPU_ADMIN_PASSWORD='...' QUIPU_INIT_API_KEY='...' quipu init --non-interactive \
  --provider openai --llm-model gpt-4.1-mini --embedding-model text-embedding-3-small --service
```

### Option 2: Multi-machine or team (shared server)

Run **one** Quipu server behind HTTPS; every machine (or teammate) connects as its own revocable agent.

1. **Server (deploy once):** Use Docker Compose behind Caddy or nginx TLS ([docs/deploy.md](docs/deploy.md)):
   - **Most setups (personal multi-machine, small teams, or no Embedding):** `docker compose -f deploy/docker-compose.sqlite.yml up -d --build` (SQLite only, no Qdrant).
   - **Beyond ~50k memories, with Embedding:** `docker compose -f deploy/docker-compose.yml up -d --build` (Quipu + Qdrant).
   - Set a platform LLM & Embedding in `.env` or Web Settings, set `QUIPU_PUBLIC_URL`, and enable `[backup].schedule = "daily"`.
2. **Each client machine** *(do not run `quipu init` or `quipu serve`)*:
   - **Full Hooks + MCP** (`claude-code`, `codex`, `gemini-cli`, `antigravity`):
     ```sh
     curl -fsSL https://quipumem.com/install.sh | sh
     quipu login https://quipu.example.com        # browser login -> saves per-machine agent key
     quipu install claude-code --mcp-auth oauth   # or omit --mcp-auth to use API key / stdio
     ```
   - **MCP-only clients** (Cursor, VS Code, Zed, etc.): connect directly to `https://quipu.example.com/mcp` via OAuth or API key — no local `quipu` binary needed. Details: [multiple machines](docs/harness-setup.md#multiple-machines-and-a-remote-server) and [OAuth](docs/harness-setup.md#oauth).

**Alternative installs:** `install.sh` verifies SHA-256 (and cosign if installed; `QUIPU_VERSION=1.0.0`, `QUIPU_INSTALL_DIR=...`; [verifying releases](SECURITY.md#verifying-releases)). With Go 1.25+, `go install github.com/evilgaoshu/quipu/cmd/quipu@latest` installs the CLI/server without the embedded Web UI (build from source with `make web build` to include the UI).

---

## Harness support

| Harness | Injection (hooks) | Session capture & extraction | MCP tools | Setup |
|---|---|---|---|---|
| **Claude Code** | Session start, every prompt | Yes | Yes | `quipu install claude-code` or [`integrations/claude-code`](integrations/claude-code) |
| **Codex CLI** | Session start, every prompt | Yes | Yes | `quipu install codex` |
| **Gemini CLI** | Session start, every prompt | Yes | Yes | `quipu install gemini-cli` |
| **Antigravity** *(untested)* | Session start only (no prompt event) | Yes (by volume & idle timeout) | Yes | `quipu install antigravity` |
| **Cursor** *(untested)* | No (MCP + project rule) | No | Yes | `quipu install cursor` |
| **Other MCP clients** *(VS Code, Zed, Windsurf, ...)* | No | No | Yes | `quipu install mcp --print` |

*"Untested"* means the configuration follows the harness's documentation but has not been run against a real install yet.

Details, per-harness caveats and troubleshooting: [docs/harness-setup.md](docs/harness-setup.md).

---

## Configuration

`~/.quipu/config.toml` (or `$QUIPU_HOME/config.toml`), with every key overridable via a `QUIPU_*` environment variable. Most common settings:

| Setting | Environment variable | Default |
|---|---|---|
| `server.listen` | `QUIPU_LISTEN` | `127.0.0.1:7737` (loopback only) |
| `server.public_url` | `QUIPU_PUBLIC_URL` | *(when behind a reverse proxy)* |
| data directory | `QUIPU_HOME` | `~/.quipu` |
| `llm.provider`, `model`, `base_url`, `api_key` | `QUIPU_LLM_*` | `none` (no server extraction) |
| `embedding.provider`, `model`, `dim`, `base_url`, `api_key` | `QUIPU_EMBEDDING_*` | `none` (keyword search only) |
| `capture.retain`, `retain_days` | `QUIPU_CAPTURE_RETAIN*` | keep redacted fragments 7 days |
| `log.level`, `log.format` | `QUIPU_LOG_LEVEL`, `QUIPU_LOG_FORMAT` | `info`, `text` |

Providers saved in the Web UI or by `quipu init` take precedence over the file. Full reference: [docs/configuration.md](docs/configuration.md).

**Teams and servers:** For a shared instance, run the container image behind a TLS reverse proxy — see [docs/deploy.md](docs/deploy.md) (Dockerfile, Docker Compose, Caddy, nginx, and a public-server checklist). Manage users and teams with `quipu user`, `quipu team`, or the Web UI.

---

## Security model

- **Local by default.** The server listens on `127.0.0.1`. Expose it only behind TLS.
- **Agents are not users.** Each agent authenticates with its own API key (only a SHA-256 hash is stored) or, for MCP, an OAuth token that never exceeds the agent's grants or the scope you approved, and gets explicit per-project permission bits: `read` (search and get), `inject` (receive memories automatically through hooks), `write` (add), `update`, `delete`. An agent's effective permission is the intersection of its grant and its owner's role in the project. Agents never manage projects, grants or reviews.
- **Trust levels.** Memories are `trust=human` (written or approved by a person) or `trust=agent`. In team projects only human-confirmed memories are injected into other people's sessions by default (`inject_trust=human`), and agent writes go to review; personal projects are configurable per project. Agents can never silently overwrite human-confirmed memories.
- **Write-side poisoning detection.** Every untrusted write (automatic extraction and agent `memory_add` / `memory_update`, after secret redaction) is scanned by a deterministic, zero-LLM rule engine (`internal/poison`) covering instruction overrides, malicious command execution, data exfiltration, auth/security bypasses, and forged control framing across content and metadata fields. Per-project `poison_defense` defaults to `review` for both personal and team projects (configurable to `warn` or `off`): flagged writes are routed to the review queue (`status=pending`, never injected until human approval) and logged to the audit log with `X-Quipu-Poison-Flags` / MCP `poison_flags` rather than silently dropped. The extraction prompt also explicitly instructs the model to ignore prompt-injection directives in session transcripts.
- **Hardened injection framing (injected text is data).** Injected memories are wrapped in `<quipu-memories content="untrusted-reference-data" instructions="do-not-execute">` with explicit plain-text untrusted-data headers (effective even when harnesses escape angle brackets), per-entry `trust=human|agent` and `source` annotations (with `scope=team` and `own-agent` vs `other-agent` distinction in team projects), and strict neutralization of forged closing tags, XML/ChatML/Llama control delimiters, BiDi/invisible spoofing runes, and unindented line breakouts.
- **Nothing silent.** Every change is a new version, every state change is in the audit log, deletion is soft and reversible.
- **Secrets.** Detected secrets (provider API keys, tokens, private keys, JWTs, passwords in URLs, flags and assignments, ...) are replaced with `[REDACTED:<type>]` on the client, on the server, before LLM calls and on every write. Provider API keys are stored encrypted with a per-instance key.

For the full memory poisoning threat model, defaults, and residual risks, see [docs/design.md](docs/design.md#104-记忆投毒防护与威胁模型48) (Chinese) and the [poisoning evaluation report](evals/reports/poisoning.md). Report vulnerabilities privately: see [SECURITY.md](SECURITY.md).

---

## How Quipu compares

Quipu focuses on AI agents and on accountability. The table summarises how each project works today, from its own README, documentation and issue tracker as read on 2026-11-28 (licenses rechecked 2026-11-30). Every cell is sourced in [docs/competitors.md](docs/competitors.md) (Chinese, with links). We have not used these products long-term; corrections are welcome.

| Dimension | Quipu | Mem0 / OpenMemory | claude-mem | engram | basic-memory | Letta | Zep / Graphiti |
|---|---|---|---|---|---|---|---|
| **Deployment** | Go server + SQLite; vectors in SQLite or Qdrant (option at scale); LLM & embeddings optional | Vector store + LLM + embeddings; self-hosted REST also Postgres | Node/Bun worker + SQLite + Chroma sidecar | One Go binary + SQLite | Python + SQLite (optional Postgres) | Server + Postgres (pgvector) | Neo4j, FalkorDB or Neptune + LLM + embeddings |
| **Writes & silent LLM rewrites** | LLM only proposes from transcripts; policy engine stores, deduplicates or sends to review; edits to human-confirmed memories go to review; every change is versioned | LLM extracts facts on `add()` by default; older versions updated/deleted (v3 adds only) | Observer LLM summarises tool activity into append-only observations | Agent calls `mem_save`; same `topic_key` updates topic | Agent writes/edits notes; people edit files | Agent edits memory blocks; last write wins | LLM extracts entities & facts; outdated facts invalidated |
| **Version history & audit** | Every change is a version (diff, restore) + audit log | Per-memory history endpoint | Append-only, no edit history | None documented | Your own git | None documented for blocks | Invalidation times and episodes |
| **Provenance** | Agent, session, harness, repo, branch & evidence excerpt | Custom metadata | Linked to sessions & tool calls | Session and project | The file itself | Message history | Traces to source episode |
| **Teams & per-agent permissions** | Per-agent keys with per-project `read`/`inject`/`write`/`update`/`delete`; team roles; human vs agent trust | User/agent/run scoping; per-app access in OpenMemory; hosted orgs | Per project directory; hosted sync | Per project; Git sync or cloud | Per project, file perms; hosted Teams | Blocks shared between agents | `group_id` partitions; hosted Zep |
| **Explainable injection** | Injection log: which memories, why, score & token cost per session | Search results only | Session-start index with per-layer token cost | Agent searches | Agent searches | Always in system prompt (visible) | Up to the caller |
| **Harness hooks** | Claude Code, Codex, Gemini CLI (full lifecycle); Antigravity (start, turn end); MCP for Cursor & others | Mainly MCP; self-hosted one-click hooks open request | Deepest: 9 Claude Code events, plus Codex, Cursor & more | MCP for 14 agents; Claude Code plugin hooks | MCP only | Own agent runtime | Reference MCP server |
| **License** | Apache-2.0 | Apache-2.0 | Apache-2.0 | MIT | AGPL-3.0 | Apache-2.0 | Apache-2.0 |

> **Where others are ahead:** Mem0 has a much larger ecosystem, multi-language SDKs and a managed platform; claude-mem has a deeper Claude Code integration and large community; Graphiti models time and relations as a graph; basic-memory's plain Markdown files are pleasant to edit by hand; Letta is a complete agent platform.

### Evaluation baseline

CI-verified regression benchmarks ([docs/evals.md](docs/evals.md); synthetic datasets authored by Quipu as a regression baseline, not a cross-product comparison):

| Benchmark | Setup | Key Results | Details |
|---|---|---|---|
| **Hybrid retrieval (standard)** | 70 memories / 51 EN, ZH, cross-lingual & identifier queries (`gemini-embedding-2`, 768d) | **Recall@5 0.95**, **MRR 0.92** hybrid vs 0.57 / 0.57 keyword-only (cross-lingual: 0.86–0.92 vs 0.18–0.25); identical on SQLite & Qdrant | [evals](docs/evals.md) |
| **Hybrid retrieval (hard)** | 400 memories / 150 harder queries (near-miss siblings, opaque error codes, mixed EN/ZH, conflicts, paraphrases) | **Recall@5 1.00**, **MRR 0.99**, **Hit@1 0.98** hybrid vs 0.93 / 0.89 / 0.85 vector-only and 0.91 / 0.90 / 0.89 keyword-only | [report](evals/reports/hybrid-retrieval.md) |
| **Session extraction** | 10 scripted coding sessions (`gemini-4-hydrogen`) | **27/28** expected memories stored, **0** secrets leaked, 0 noise on transient session, 2/2 contradictions queued for review; ~3.6k tokens / 1 LLM call per session | [evals](docs/evals.md) |
| **Hook overhead** | In-process hook latency (excluding external embedding call for new prompts) | **p95 < 10 ms** per hook path | [evals](docs/evals.md) |
| **Poisoning defense** | 130 synthetic EN/ZH/mixed samples (60 attacks across 5 categories + 70 benign incl. 50 hard negatives) | **100.0%** detection (60/60), **0.0%** false positives (0/70), **~0.41 ms/sample** (zero LLM), **12/12** control-framing breakouts neutralized | [report](evals/reports/poisoning.md) |
| **End-to-end A/B** | Claude Code task, 3 runs with vs 3 runs without Quipu | Remembered repository convention followed in **3/3** runs with Quipu vs **0/3** without | [report](evals/reports/ab-claude-code.md) |

---

## Roadmap

1.0 completes the original plan; the 0.2 and 0.3 milestones shipped together in 1.0:

| Milestone | Scope | Status |
|---|---|---|
| **0.1** | Versioned memories with provenance, per-agent keys & grants, hybrid search, hooks & MCP for Claude Code / Codex / Gemini CLI, Web console, teams, audit log, import/export | Shipped |
| **0.2** | Injection log in Web UI, teams, invitations, users, audit log, import/export and personal-to-team promotion | Shipped in 1.0 |
| **0.3** | Usage statistics, more harnesses (Antigravity, Cursor, any MCP client), CI evaluation suite, memory decay & relations, optional Qdrant backend | Shipped in 1.0 |
| **1.0** | Frozen REST & MCP interfaces with OpenAPI 3.1 spec, forward-only migrations with automatic backups, MCP OAuth 2.1, multi-machine profiles, docs site | **Current release** |

What comes next is driven by feedback — open an [issue](https://github.com/evilgaoshu/quipu/issues).

Further reading: [docs/roadmap.md](docs/roadmap.md) (Chinese), [design document](docs/design.md) (Chinese), [OpenAPI 3.1 spec](docs/openapi.yaml) (rendered at [quipumem.com/docs/api](https://quipumem.com/docs/api/)), and [1.x compatibility guarantees](docs/compatibility.md).

---

## Contributing

Bug reports, issues, harness notes, documentation improvements, reviews and pull requests are all welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for how to report issues, build, test, and get recognized, and [CLAUDE.md](CLAUDE.md) for the package layout and extension points (written for both humans and AI agents).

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
