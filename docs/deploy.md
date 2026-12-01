# Deploying Quipu for a team

A team deployment is one Quipu container (or process) with an embedded
SQLite database behind a TLS reverse proxy, plus Qdrant, the recommended
vector backend for team servers. This guide covers the container image,
Docker Compose, Qdrant, Caddy and nginx.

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
- Vectors are stored in SQLite as well unless you use the Qdrant backend,
  which is recommended for team servers (see [Qdrant](#qdrant) below).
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
password changed in the Web UI. It is an initial password: the first Web
sign-in asks for a new one (set `QUIPU_ADMIN_PASSWORD_TEMPORARY=false` to keep
it). If you start without a password, set one
afterwards:

```bash
printf '%s\n' 'new-password' | docker exec -i quipu quipu user passwd --password-stdin
```

## Docker Compose

`deploy/docker-compose.yml` is the recommended server setup: Quipu plus
[Qdrant](#qdrant) as the vector backend. Both services are hardened
(read-only root file system, no capabilities, `no-new-privileges`); Quipu is
bound to `127.0.0.1` so that only the reverse proxy on the same host can
reach it, and Qdrant sits on an internal network with no published port and
no route out, behind an API key.

```bash
cd deploy
cp env.example .env       # edit: QUIPU_ADMIN_PASSWORD, QUIPU_PUBLIC_URL, QUIPU_QDRANT_API_KEY, ...
docker compose up -d --build
docker compose ps         # both services show (healthy) after ~20 s
```

For a small instance without Qdrant (vectors in the SQLite database), use
`deploy/docker-compose.sqlite.yml` instead:
`docker compose -f docker-compose.sqlite.yml up -d --build`. Both files use
the same project name and data volume.

`.env` is ignored by git; keep it that way. Variables:

| Variable | Purpose |
|---|---|
| `QUIPU_PUBLIC_URL` | The URL users and agents use, e.g. `https://memory.example.com`. Used for invitation links and secure cookies. |
| `QUIPU_ADMIN_USER`, `QUIPU_ADMIN_PASSWORD` | First admin account (password only applied on first start). |
| `QUIPU_SECRET_KEY` | Optional master key (32 bytes, base64 or hex) for provider API keys saved in the database. Without it `secret.key` is generated in the volume: back up the volume, or the stored keys become unreadable. |
| `QUIPU_QDRANT_API_KEY` | Qdrant API key, given to both services (e.g. `openssl rand -hex 32`). Required by `docker-compose.yml`. |
| `QUIPU_PORT` | Host port on 127.0.0.1 (default 7737). |
| `QUIPU_EMBEDDING_*`, `QUIPU_LLM_*` | Optional providers from the environment; they can also be set in the Web UI (Settings). |

Health: the image's `HEALTHCHECK` runs `quipu healthcheck`, which calls
`GET /healthz`; Qdrant's health check calls its `/readyz`, and Quipu starts
once Qdrant is ready.

Administrative commands run inside the container:

```bash
docker compose exec quipu quipu user add alice --password-stdin < alice-password.txt
docker compose exec quipu quipu team create backend --user alice
docker compose exec quipu quipu agent create ci-codex --user alice
docker compose exec quipu quipu doctor        # includes the Qdrant checks
```

## Qdrant

Qdrant is the recommended vector backend for team and server deployments.
The built-in index (float32 vectors in SQLite, exact brute-force search in
process) stays the default of the binary and is fine for a personal
instance or a small team, up to about 100 000 memories. With Qdrant the
vectors leave the database file and the Quipu process (no index held in
memory, no load at start-up), and searches are filtered inside Qdrant. See
[`evals/reports/qdrant-scale.md`](../evals/reports/qdrant-scale.md)
for latency and recall at 10 000 and 100 000 vectors.

`deploy/docker-compose.yml` sets it up (`QUIPU_INDEX_BACKEND=qdrant`,
`QUIPU_QDRANT_URL=http://qdrant:6333`, `QUIPU_QDRANT_API_KEY`). Without
Compose, set the same keys in `config.toml`:

```toml
[index]
backend = "qdrant"
qdrant_url = "http://127.0.0.1:6333"
# qdrant_api_key = ""              # or QUIPU_QDRANT_API_KEY
# qdrant_collection_prefix = "quipu"
```

How it behaves:

- SQLite remains the source of truth: memories, permissions and the list of
  embedding spaces stay in the database. Qdrant holds the vectors, one
  collection per embedding model, named `quipu__<provider>_<model>__<dim>`
  (for example `quipu__gemini_gemini_embedding_2__768`), with a payload of
  `project_id`, `kind`, `mode` and `trust` (each with a keyword index).
- Searches are filtered in Qdrant by the projects the caller may read (and
  by kind, mode or trust when the request asks), so every candidate it
  returns is usable. The payload is only a copy: every result is still
  re-checked against SQLite (status, project, permissions) before it is
  returned, so a stale payload can at worst hide a memory from the semantic
  half of a search for a moment, never show one that should not be seen.
  Memory changes update the payload through the same background index jobs
  that embed new content.
- If the Qdrant data is lost, Quipu finds the missing vectors at start-up
  and re-embeds them; `quipu reindex` (or **Rebuild index** in the Web UI)
  does the same on demand, and also recreates missing payload indexes and
  fixes outdated payloads. Changing the embedding model creates a new
  collection; `quipu reindex --prune` deletes the collections of retired
  models.
- Keyword search keeps working if Qdrant is unreachable; semantic search
  returns a notice until it is back.
- `quipu doctor` checks the server (reachable, API key accepted, version)
  and, for each embedding model in use, that its collection exists, has the
  model's dimension and payload indexes, and holds as many points as SQLite
  expects.

### Moving vectors between SQLite and Qdrant

Nothing is re-embedded when you switch backends, as long as the vectors
exist:

- **SQLite to Qdrant**: set `index.backend = "qdrant"` and `qdrant_url`
  (with Compose: move from `docker-compose.sqlite.yml` to
  `docker-compose.yml`). The next `quipu serve` start, or `quipu reindex`
  when no server is running, uploads the vectors stored in the database and
  removes them from it.
- **Qdrant to SQLite**: set `index.backend = "sqlite"` but keep
  `qdrant_url` (and the API key) while Qdrant is still running (with
  Compose: `QUIPU_INDEX_BACKEND=sqlite` in `.env`, then
  `docker compose up -d`). The next start, or `quipu reindex`, copies the
  vectors back into the database. If Qdrant cannot be reached, nothing is
  dropped and the error says so; start Qdrant and try again. Once copied,
  `qdrant_url` can go (with Compose: switch to `docker-compose.sqlite.yml`).
  With `backend = "sqlite"` and no `qdrant_url`, vectors that were in
  Qdrant are re-embedded in the background instead.

`quipu doctor` shows where the vectors are and what the next start will do.

### Upgrading Qdrant

Qdrant upgrades its storage one minor version at a time. Earlier versions
of this setup (`docker-compose.qdrant.yml`, now an empty override kept for
old command lines) used Qdrant 1.12; to jump to the pinned version without
stepping through every release, park the vectors in SQLite first:

1. `QUIPU_INDEX_BACKEND=sqlite` in `.env`, `docker compose up -d`: Quipu
   copies the vectors into SQLite (check with
   `docker compose exec quipu quipu doctor`).
2. `docker compose down`, `docker volume rm quipu_qdrant-data`, pull the new
   file, remove `QUIPU_INDEX_BACKEND` from `.env`.
3. `docker compose up -d`: the new Qdrant starts empty and Quipu uploads the
   vectors again.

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

By default Quipu does not trust forwarding headers: login, OAuth and
registration rate limits and the audit log use the TCP peer, which behind a
proxy is the proxy (all clients share one bucket: stricter, not weaker).
To key them by the real client, list your proxies in
`server.trusted_proxies` (`QUIPU_TRUSTED_PROXIES=127.0.0.1,::1` for a proxy
on the same host). Only requests whose TCP peer is in the list have their
`X-Forwarded-For` read (or `Forwarded` / `X-Real-IP`, see
`server.client_ip_header`), right to left, skipping trusted proxies; the
first other address is the client, so addresses a client adds itself are
never used. Make sure the proxy appends to `X-Forwarded-For` (nginx:
`proxy_add_x_forwarded_for`; Caddy does by default). Hook ingestion never
trusts forwarded requests to come from the server's own machine, whatever
this setting says.

Request bodies must arrive within `server.read_timeout` (30s; imports
`server.import_read_timeout`, 10m), which protects against clients that
send a body very slowly. Responses are not limited, so MCP streams and
large exports are unaffected.

The Web UI is served with a strict `Content-Security-Policy` (scripts and
styles only from Quipu itself, no inline scripts, `frame-ancestors 'none'`);
other responses get `default-src 'none'`. If your proxy adds its own CSP,
do not loosen it for Quipu's paths.

## Public deployment checklist

A server reachable from the internet (a personal VPS shared by your
machines, or a team server) also exposes the Web sign-in and the OAuth
authorization server for MCP clients. Before opening it up:

- **HTTPS only.** Terminate TLS at the proxy and do not expose port 7737
  directly (`QUIPU_LISTEN=127.0.0.1:7737`). Passwords, session cookies, API
  keys and OAuth tokens all travel in requests; the MCP authorization
  specification requires HTTPS for every authorization endpoint (only
  loopback redirect URIs may be plain `http`).
- **`server.public_url`** (`QUIPU_PUBLIC_URL`) set to the external base URL,
  e.g. `https://quipu.example.com`, without a path. It is the OAuth issuer
  and the MCP resource identifier (`<public_url>/mcp`) in the metadata
  documents and in every token's audience; without it they are derived from
  the request's `Host`, which behind a proxy may be wrong. Serve Quipu at the
  root of its host name: the `/.well-known/oauth-*` documents must be
  reachable there. After changing `public_url`, existing OAuth tokens no
  longer match and clients sign in again.
- **`auth.cookie_secure = true`** (`QUIPU_COOKIE_SECURE=true`), so the session
  cookie is never sent over plain HTTP even if the proxy forgets
  `X-Forwarded-Proto`.
- **Dynamic client registration.** `POST /oauth/register` lets any MCP client
  register itself (limited to `oauth.registration_rate` per IP per hour,
  default 10; unused registrations are deleted after 30 days). Registering
  grants nothing by itself, every authorization needs a signed-in user's
  consent, but if your clients identify with Client ID Metadata Documents
  (Claude Code and Codex do) you can turn it off:
  `oauth.dynamic_registration = false`. `oauth.client_metadata_documents`
  makes Quipu fetch the client's `https://` metadata URL; it never connects
  to private, loopback or link-local addresses. `oauth.enabled = false`
  turns OAuth off entirely (API keys only).
- **Strong passwords and few admins**; sign-in attempts are rate limited per
  IP and per user name, on the Web UI and on the OAuth sign-in page.
- **Review authorizations**: `GET /v1/agents/{id}/oauth-grants` lists each
  client authorized for an agent, with its last use; revoke what you do not
  recognise. The audit log records registrations (`oauth.client_register`),
  consents (`oauth.authorize`, `oauth.deny`), token issue and refresh,
  revocations and detected token replays (`oauth.code_replay`,
  `oauth.refresh_replay`).
- **Backups** of the data volume (below).

The OAuth settings (`[oauth]` in `config.toml`) are listed in the
[configuration reference](configuration.md#oauth).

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
   never gets more than its owner's role allows. On each of their machines,
   `quipu login https://quipu.example.com` creates (or picks) the machine's
   agent through the browser and stores its key for the hooks; see
   [multiple machines](harness-setup.md#multiple-machines-and-a-remote-server).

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
