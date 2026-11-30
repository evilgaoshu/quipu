# Deploying Quipu for a team

Quipu is a single binary with an embedded SQLite database, so a team
deployment is one container (or one process) behind a TLS reverse proxy.
This guide covers the container image, Docker Compose, Caddy and nginx.

> Running it just for yourself? `quipu init && quipu serve` on your own
> machine is enough; nothing here is required.

## What runs where

```
 agents (Claude Code, Codex, ...) ──MCP /mcp, hooks /v1──┐
 browsers (Web UI) ─────────────────────── HTTPS ─────────┤
                                                          ▼
                                        reverse proxy (Caddy / nginx), TLS
                                                          │ http://127.0.0.1:7737
                                                          ▼
                                     quipu serve (container, user nonroot)
                                        /data: quipu.db, config.toml, secret.key
```

- All state is in `/data` (a Docker volume): the SQLite database (WAL mode),
  `config.toml` and, if you do not set `QUIPU_SECRET_KEY`, the generated
  `secret.key` that encrypts provider API keys saved from the Web UI.
- Vectors are stored in SQLite as well, unless you choose the optional
  Qdrant backend (see [Qdrant](#qdrant-optional) below).
- Quipu runs a single process; do not start two containers on the same
  volume.

## The image

```bash
docker build -t quipu .
```

The Dockerfile is multi-stage: Node builds the Web UI, Go builds a static
binary (`CGO_ENABLED=0`) with the UI embedded, and the runtime image is
`gcr.io/distroless/static-debian12:nonroot` (about 32 MB, no shell, runs as
uid 65532). Pass `--build-arg VERSION=v0.2.0` to stamp the version shown by
`quipu version` and `/healthz`.

Run it directly:

```bash
docker run -d --name quipu \
  -p 127.0.0.1:7737:7737 \
  -v quipu-data:/data \
  -e QUIPU_ADMIN_PASSWORD='choose-a-long-password' \
  -e QUIPU_PUBLIC_URL=https://memory.example.com \
  --read-only --tmpfs /tmp --cap-drop ALL \
  quipu
```

On first start (`QUIPU_INIT=1` is set in the image) the container creates
the config, the database, an admin user (`QUIPU_ADMIN_USER`, default
`admin`) with its personal project, and sets the admin's Web password from
`QUIPU_ADMIN_PASSWORD_FILE` or `QUIPU_ADMIN_PASSWORD`. The password is only
applied while the admin has none, so later restarts never overwrite a
password changed in the Web UI. If you start without a password, set one
afterwards:

```bash
printf '%s\n' 'new-password' | docker exec -i quipu quipu user passwd --password-stdin
```

## Docker Compose

`deploy/docker-compose.yml` runs one hardened service (read-only root file
system, no capabilities, `no-new-privileges`) bound to `127.0.0.1` so that
only the reverse proxy on the same host can reach it.

```bash
cd deploy
cp env.example .env       # edit: QUIPU_ADMIN_PASSWORD, QUIPU_PUBLIC_URL, ...
docker compose up -d --build
docker compose ps         # STATUS shows (healthy) after ~10 s
```

`.env` is ignored by git; keep it that way. Variables:

| Variable | Purpose |
|---|---|
| `QUIPU_PUBLIC_URL` | The URL users and agents use, e.g. `https://memory.example.com`. Used for invitation links and secure cookies. |
| `QUIPU_ADMIN_USER`, `QUIPU_ADMIN_PASSWORD` | First admin account (password only applied on first start). |
| `QUIPU_SECRET_KEY` | Optional master key (32 bytes, base64 or hex) for provider API keys saved in the database. Without it `secret.key` is generated in the volume: back up the volume, or the stored keys become unreadable. |
| `QUIPU_PORT` | Host port on 127.0.0.1 (default 7737). |
| `QUIPU_EMBEDDING_*`, `QUIPU_LLM_*` | Optional providers from the environment; they can also be set in the Web UI (Settings). |

Health: the image's `HEALTHCHECK` runs `quipu healthcheck`, which calls
`GET /healthz`.

Administrative commands run inside the container:

```bash
docker compose exec quipu quipu user add alice --password-stdin < alice-password.txt
docker compose exec quipu quipu team create backend --user alice
docker compose exec quipu quipu agent create ci-codex --user alice
```

## Qdrant (optional)

The built-in vector index (float32 vectors in SQLite, brute-force search in
process) is sized for about 100 000 memories. For more, or to keep vectors
out of the database file, store them in [Qdrant](https://qdrant.tech):

```bash
cd deploy
docker compose -f docker-compose.yml -f docker-compose.qdrant.yml up -d --build
```

`docker-compose.qdrant.yml` adds a `qdrant` service (no published port,
data in the `qdrant-data` volume) and sets `QUIPU_INDEX_BACKEND=qdrant`,
`QUIPU_QDRANT_URL=http://qdrant:6333`. It requires `QUIPU_QDRANT_API_KEY`
in `deploy/.env` (e.g. `openssl rand -hex 32`), which is passed to both
services.
Without Compose, set the same keys in `config.toml`:

```toml
[index]
backend = "qdrant"
qdrant_url = "http://127.0.0.1:6333"
# qdrant_api_key = ""              # or QUIPU_QDRANT_API_KEY
# qdrant_collection_prefix = "quipu"
```

How it behaves:

- SQLite remains the source of truth: memories, permissions and the list of
  embedding spaces stay in the database, and every search result is still
  re-checked there. Qdrant only holds the vectors, one collection per
  embedding model, named `quipu__<provider>_<model>__<dim>` (for example
  `quipu__gemini_gemini_embedding_2__768`).
- Switching an existing instance from `sqlite` to `qdrant` uploads the
  vectors already in the database on the next start; nothing is re-embedded.
  Switching back re-embeds in the background.
- If the Qdrant data is lost, Quipu finds the missing vectors at start-up
  and re-embeds them; `quipu reindex` (or **Rebuild index** in the Web UI)
  does the same on demand. Changing the embedding model creates a new
  collection; `quipu reindex --prune` deletes the collections of retired
  models.
- Keyword search keeps working if Qdrant is unreachable; semantic search
  returns a notice until it is back.

## Reverse proxy and TLS

Two examples are in `deploy/`; both forward to `127.0.0.1:7737` and set
`X-Forwarded-Proto`, which makes Quipu mark the session cookie `Secure`.

- **Caddy** (`deploy/Caddyfile`): automatic certificates. Replace the host
  name and run `caddy run --config deploy/Caddyfile`.
- **nginx** (`deploy/nginx.conf`): bring your own certificates (for example
  certbot). Copy to `/etc/nginx/conf.d/quipu.conf`.

Both turn off buffering and compression for `/mcp`. MCP uses Streamable
HTTP: a buffering proxy would hold streamed responses until they end. Both
also raise the request size limit to 70 MB because imports accept files up
to 64 MiB.

Quipu does not trust `X-Forwarded-For` for security decisions: login rate
limits use the proxy's address (stricter, not weaker), and the audit log
records the forwarded header separately as information only.

## First steps after deploying

1. Log in at `QUIPU_PUBLIC_URL` as the admin.
2. Create users (Web UI or `quipu user add`), or create a team and send
   invitation links: `POST /v1/teams/{id}/invites` returns a one-time code
   and a link `<public url>/invite/<code>`; new people register with it,
   existing users accept it.
3. Create team projects. They start with the cautious policy: agent writes
   and extracted memories wait for review, and only human-confirmed
   memories are injected automatically.
4. Each person creates their agents and grants them projects. An agent
   never gets more than its owner's role allows.

## Backups and upgrades

- Back up the `quipu-data` volume (and `QUIPU_SECRET_KEY` if you set one).
  For a consistent copy while running, export instead:
  `docker compose exec quipu quipu export > backup.jsonl` (lossless:
  projects, memories, history; never agent keys or provider keys).
- Upgrades: rebuild or pull the new image and `docker compose up -d`.
  Database migrations run automatically at startup and only move forward.
  Before migrating, Quipu copies the database to
  `quipu.db.bak-<schema version>-<UTC time>` in the data directory and keeps
  the newest three copies. To see what an upgrade will do first, run the new
  binary with `quipu migrate --dry-run`. Downgrading is not supported: to go
  back, stop the server, restore the backup as `quipu.db` and start the old
  version. Within 1.x, upgrades keep the REST API, MCP tools, CLI and
  configuration compatible; see [compatibility](compatibility.md).

## Without containers

The same layout works with the release binary under systemd: run
`quipu serve` as a dedicated user with `QUIPU_HOME=/var/lib/quipu`,
`QUIPU_LISTEN=127.0.0.1:7737`, and the reverse proxy in front.
