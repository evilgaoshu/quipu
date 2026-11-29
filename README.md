# Quipu

**Transparent, auditable memory for coding agents — for individuals and small teams.**

> A *quipu* is the Inca knotted-string record: a main cord, pendant cords, and knots that encode information, kept by record keepers for the whole community. In Quipu, a **project** is a cord, each **memory** is a knot, and every **agent** is a record keeper with explicit permissions.

> **Status:** early development. The server skeleton, storage, permissions and API keys work; search, hooks and the Web UI are in progress. See the [design document](docs/design.md) and [roadmap](docs/roadmap.md) (Chinese).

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
- **Zero-dependency by default**: one static binary with SQLite inside. Without an embedding provider it falls back to keyword (FTS5) search; Qdrant is optional.
- **Web console**: browse and edit memories, review queue, import and export, usage stats, provider settings.

## Quick start

Binary releases are not published yet; build from source with Go 1.25+:

```bash
git clone https://github.com/evilgaoshu/quipu && cd quipu
make build                      # CGO_ENABLED=0, produces bin/quipu

bin/quipu init                  # ~/.quipu (or $QUIPU_HOME): config.toml, quipu.db, admin user, "personal" project
bin/quipu agent create laptop --harness claude-code   # prints an API key once
bin/quipu serve                 # http://127.0.0.1:7737
```

Check it:

```bash
export QUIPU_API_KEY=qp_...     # the key printed above
curl http://127.0.0.1:7737/healthz
curl -H "Authorization: Bearer $QUIPU_API_KEY" http://127.0.0.1:7737/v1/auth/me
bin/quipu doctor
```

MCP is served over Streamable HTTP at `http://127.0.0.1:7737/mcp` with the same `Authorization: Bearer` header.

## Configuration

`~/.quipu/config.toml` (created by `quipu init`, mode 0600). Every key can be overridden with a `QUIPU_*` environment variable, e.g. `QUIPU_LISTEN`, `QUIPU_DB_PATH`, `QUIPU_LLM_PROVIDER`, `QUIPU_LLM_API_KEY`, `QUIPU_EMBEDDING_PROVIDER`, `QUIPU_EMBEDDING_MODEL`, `QUIPU_EMBEDDING_DIM`. LLM and embedding providers are `openai` (any OpenAI-compatible endpoint via `base_url`) or `gemini`; both are optional.

## Stack

Go single binary · `net/http` · MCP Go SDK (Streamable HTTP) · SQLite (WAL + FTS5, pure-Go `modernc.org/sqlite`) · in-process vector search (optional Qdrant) · OpenAI-compatible / Gemini providers · React + Vite (embedded)

## Development

See [CLAUDE.md](CLAUDE.md) for conventions, the package layout, extension points and the migration numbering scheme.

```bash
make lint test build   # gofmt, go vet, go test -race, build
make cross             # linux/darwin/windows × amd64/arm64
```

## License

[Apache-2.0](LICENSE)
