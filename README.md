# Quipu

**Transparent, auditable memory for coding agents — for individuals and small teams.**

> A *quipu* is the Inca knotted-string record: a main cord, pendant cords, and knots that encode information, kept by record keepers for the whole community. In Quipu, a **project** is a cord, each **memory** is a knot, and every **agent** is a record keeper with explicit permissions.

> **Status:** design phase. See the [design document](docs/design.md) and [roadmap](docs/roadmap.md) (Chinese). Nothing is usable yet.

## Why

Existing memory layers work, but for coding agents they tend to:

- rewrite or delete memories silently,
- lose track of where a memory came from,
- give every agent all-or-nothing access,
- rely on the model remembering to search, instead of integrating with the harness lifecycle.

## What Quipu aims to be

- **Auditable**: every memory is versioned, has a provenance trail (agent, session, repo, branch, excerpt), and can be restored. Agents cannot silently overwrite human-approved memories.
- **Permissioned**: personal and team projects; per-agent, per-project grants for `read` / `inject` / `write` / `update` / `delete`.
- **Implicit and on-demand memory**: `pinned` and `auto` memories are injected by hooks; `manual` memories are only reachable through search.
- **Harness-native**: a Claude Code plugin (hooks + MCP) first; MCP for everything else.
- **Zero-dependency by default**: SQLite plus Qdrant local mode in a single process. Switch to a Qdrant server for teams.
- **Web console**: browse and edit memories, review queue, import and export, usage stats, provider settings.

## Planned stack

FastAPI · FastMCP · SQLite (WAL + FTS5) · Qdrant · OpenAI-compatible / Anthropic LLMs · fastembed or API embeddings · React + Vite

## License

[Apache-2.0](LICENSE)
