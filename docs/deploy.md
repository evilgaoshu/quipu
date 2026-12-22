# Deploying a shared server

Use this guide when running **one** central Quipu server behind HTTPS — either for **your own multiple machines (VPS)** or for a **team**. Quipu does not sync SQLite databases between machines; every client machine connects to this server as its own revocable agent.

> Running on a single personal machine? `quipu init && quipu install <harness>` locally is enough — nothing on this page is required.

## Recommended server setups

| Scenario | Compose file | Required | Recommended optional |
|---|---|---|---|
| **Most setups** *(personal multi-machine, teams, or no Embedding)* | [`deploy/docker-compose.sqlite.yml`](../deploy/docker-compose.sqlite.yml) | Quipu container (built-in SQLite) + TLS reverse proxy (Caddy/nginx) + `QUIPU_PUBLIC_URL` + admin password (plus 2FA for teams) | Platform LLM & Embedding, MCP OAuth, `[backup].schedule = "daily"`. *Skip Qdrant.* |
| **Large instance** *(beyond ~50k memories, with Embedding)* | [`deploy/docker-compose.yml`](../deploy/docker-compose.yml) | Quipu + **Qdrant** + TLS reverse proxy (Caddy/nginx) + `QUIPU_PUBLIC_URL` + admin password/2FA | Platform LLM & Embedding (Qdrant only stores vectors when Embedding is configured), MCP OAuth, `[backup].schedule = "daily"`. |

On client machines, **do not run `quipu init` or `quipu serve`**: install the `quipu` CLI and run `quipu login <url>` + `quipu install <harness>` for full Hooks + MCP, or connect MCP-only clients directly to `<url>/mcp` (see [multiple machines](harness-setup.md#multiple-machines-and-a-remote-server)).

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
  an option for large instances (see [Qdrant](#qdrant) below).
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

Most instances do not need Qdrant (vectors stay in the SQLite database). Use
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

Health: the image's `HEALTHCHECK` runs `quipu healthcheck`, which probes
`GET /healthz` on the local listen address (`QUIPU_LISTEN` / `server.listen`,
rewriting wildcard hosts to loopback) rather than `QUIPU_PUBLIC_URL` (pass
`--public` to probe `QUIPU_PUBLIC_URL`, or `--url` for an explicit base URL);
Qdrant's health check calls its `/readyz`, and Quipu starts once Qdrant is
ready.

Administrative commands run inside the container:

```bash
docker compose exec quipu quipu user add alice --password-stdin < alice-password.txt
docker compose exec quipu quipu team create backend --user alice
docker compose exec quipu quipu agent create ci-codex --user alice
docker compose exec quipu quipu doctor        # includes the Qdrant checks
```

## Qdrant

Qdrant is an optional vector backend for large instances, worth considering beyond roughly 50 000 memories. It only applies **when an Embedding provider is configured** (without an embedding provider, Quipu uses SQLite FTS5 keyword search and stores no vectors in Qdrant).
The built-in index (float32 vectors in SQLite, exact brute-force search in
process) stays the default of the binary and is fine for a personal
instance, personal multi-machine VPS, or a small team, up to about 100 000 memories. With Qdrant the
vectors leave the database file and the Quipu process (no index held in
memory, no load at start-up), and searches are filtered inside Qdrant. See
[`evals/reports/qdrant-scale.md`](../evals/reports/qdrant-scale.md)
for latency and recall at 10 000 and 100 000 vectors.

Below that size, use `deploy/docker-compose.sqlite.yml`, which runs without
Qdrant. `deploy/docker-compose.yml` sets Qdrant up (`QUIPU_INDEX_BACKEND=qdrant`,
`QUIPU_QDRANT_URL=http://qdrant:6333`, `QUIPU_QDRANT_API_KEY`). Without
Compose, set the same keys in `config.toml`:

```toml
[index]
backend = "qdrant"
qdrant_url = "http://127.0.0.1:6333"
# qdrant_api_key = ""              # or QUIPU_QDRANT_API_KEY
# qdrant_collection_prefix = "quipu"
# qdrant_hnsw_ef = 0               # 0 = auto; set > 0 to override HNSW ef
# qdrant_exact_threshold = 10000   # exact scan for narrowed filters up to N vectors (0 = off)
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
- **Admin password and two-factor authentication (2FA).** Always set a strong admin password (`QUIPU_ADMIN_PASSWORD` / `QUIPU_ADMIN_PASSWORD_FILE` in containers, or `quipu user passwd` when promoting a local loopback install — local installs skip setting a password by default, and remote Web login is disabled until a password is set). Enable **two-factor authentication (TOTP)** in Web Settings for every administrator account, and consider enforcing 2FA server-wide (`PUT /v1/settings/security` or Settings → Security) for team instances. Keep the number of admins small; sign-in attempts are rate limited per IP and per user name on both the Web UI and the OAuth sign-in page.
- **Loopback quick sign-in disabled behind proxies.** `POST /v1/auth/local-ticket` (`quipu open`) is automatically disabled whenever `server.public_url` is non-loopback, `server.listen` is non-loopback, or the TCP peer is in `server.trusted_proxies` (and also rejects non-loopback `Host` headers and proxy forwarding headers). The bundled `deploy/nginx.conf` and `deploy/Caddyfile` additionally block `/v1/auth/local-ticket` at the proxy as defense in depth.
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

1. Log in at `QUIPU_PUBLIC_URL` as the admin, change the initial password if prompted, and enable two-factor authentication (Settings → Security; recommended for all public/team servers).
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
5. Run `quipu report usage --since 7d` (Experimental) once a week from your
   workstation—or `quipu doctor` on the server—to verify that hooks are
   capturing transcript fragments, extraction is not silently skipped, and the
   review queue stays manageable.

## Backups and upgrades

### On-demand backups (`quipu backup`)

`quipu backup` writes a consistent SQLite snapshot using `VACUUM INTO`. It is
safe to run while `quipu serve` is running and handling traffic. Output files
are written atomically with mode `0600` into `[backup].dir`
(`<home>/backups` by default) as `quipu-<UTC>.db` (or `.db.gz` with `--gzip`).

Common flags:

- `-o, --out <file|dir>` — write a timestamped file into a directory, or write
  to an exact file path (use `--overwrite` to replace an existing file).
- `--gzip` — compress the snapshot with gzip (`.db.gz`, or `.tar.gz` with
  `--include-secret-key`).
- `--json` — print a JSON report (path, format, size, schema version, duration).
- `--include-secret-key` — **off by default**; see below.

**Handling `secret.key`:** by default `quipu backup` backs up only the SQLite
database and reminds you to back up `<home>/secret.key` (or `QUIPU_SECRET_KEY`
if supplied via environment) separately. Keeping the encryption key apart from
database backups means a leaked database copy cannot decrypt stored provider API
keys or 2FA secrets. Store `secret.key` / `QUIPU_SECRET_KEY` in your secret
manager or an encrypted vault.

If you explicitly want a single self-contained archive, pass
`--include-secret-key` (requires `<home>/secret.key` to exist). Quipu writes a
tar archive (`.tar`, or `.tar.gz` with `--gzip`) containing `quipu.db`,
`secret.key` and `manifest.json`. **Trade-off:** anyone who obtains that archive
can decrypt stored provider API keys and 2FA secrets, so only use it when the
archive is encrypted in transit and at rest (for example with `age`, `gpg` or
encrypted object storage) and kept at mode `0600`.

**systemd:**

```bash
# Compressed database snapshot in /var/backups/quipu/ (mode 0600)
sudo -u quipu QUIPU_HOME=/var/lib/quipu \
  quipu backup --gzip --out /var/backups/quipu/

# Back up /var/lib/quipu/secret.key separately to your secret store.
# Only if you encrypt the archive at rest:
sudo -u quipu QUIPU_HOME=/var/lib/quipu \
  quipu backup --gzip --include-secret-key --out /var/backups/quipu/
```

**Docker / Compose:** the container runs as uid `65532` (`nonroot`) with a
read-only root file system, so write snapshots inside `/data/backups` (the
`quipu-data` volume) or a bind-mounted backup directory owned by `65532:65532`:

```bash
cd deploy
# Write into /data/backups inside the quipu-data volume:
docker compose exec quipu quipu backup --gzip
# Copy a snapshot off the host (replace with the printed filename):
docker compose cp quipu:/data/backups/quipu-20261201T030000Z.db.gz ./
```

For a portable logical export (projects, memories and version history as JSONL,
never agent keys or provider keys), `quipu export` remains available:
`docker compose exec quipu quipu export > backup.jsonl`.

### Scheduled snapshots

`quipu serve` can take automatic online-safe snapshots in the background when
`[backup].schedule` is configured (see
[configuration reference](configuration.md#backup)):

- `schedule` (`QUIPU_BACKUP_SCHEDULE`, default disabled): `"daily"` (03:00 UTC),
  `"hourly"`, a daily UTC clock time `"HH:MM"` (e.g. `"02:30"`), or a Go
  duration `>= 1m` (e.g. `"12h"`, `"24h"`).
- `dir` (`QUIPU_BACKUP_DIR`, default `"backups"`, resolved against
  `QUIPU_HOME`).
- `keep` (`QUIPU_BACKUP_KEEP`, default `7`): number of scheduled snapshots
  (`quipu-scheduled-*.db[.gz]`) retained after each successful run (`0` keeps
  all). Manual backups in the same directory are never pruned.
- `compress` (`QUIPU_BACKUP_COMPRESS`, default `true`): gzip-compress scheduled
  snapshots.

Scheduled snapshots **never** include `secret.key`. Keep `secret.key` (or
`QUIPU_SECRET_KEY`) backed up separately, and copy `[backup].dir` off-host so a
disk loss does not take both the live database and its snapshots.

**systemd:** add `[backup]` to `/var/lib/quipu/config.toml` (or set
`QUIPU_BACKUP_*` in the systemd unit) and restart `quipu`:

```toml
[backup]
schedule = "daily"
dir = "/var/backups/quipu"   # owned by quipu, mode 0700
keep = 7
compress = true
```

**Docker / Compose:** either add `[backup]` to `/data/config.toml` inside the
`quipu-data` volume, or pass `QUIPU_BACKUP_SCHEDULE=daily` (and optional
`QUIPU_BACKUP_KEEP`, `QUIPU_BACKUP_DIR`) in `services.quipu.environment`. With
the default `dir = "backups"`, snapshots are written to `/data/backups` inside
the volume; to write directly to a host directory, mount a directory owned by
uid `65532` (for example `/srv/quipu-backups:/backups`) and set
`QUIPU_BACKUP_DIR=/backups`.

**Monitoring scheduled backups:**

- **`quipu doctor`** (`docker compose exec quipu quipu doctor` or
  `sudo -u quipu QUIPU_HOME=/var/lib/quipu quipu doctor`) reads
  `<home>/backup-status.json` and reports the configured schedule, next UTC run
  time, directory/status-file permission warnings (expects `0700` / `0600`), and
  the latest backup result (`ok` with time, path, size and retained count;
  `warn` with the error and last good backup time on failure).
- **Server logs** record completion and failures under `component=backup`.
- **Audit log** records `backup.scheduled_succeeded` and
  `backup.scheduled_failed` (actor `system/backup`), visible in the Web UI audit
  log and `GET /v1/audit`.

### Restoring (`quipu restore`)

`quipu restore <file>` accepts `.db`, `.db.gz`, `.tar` and `.tar.gz` backups
(format is auto-detected).

What it does:

1. **Refuses if the database is in use.** Stop `quipu serve` first: `quipu
   restore` probes `/healthz` and checks for an exclusive SQLite/WAL lock,
   refusing to touch the live database if any server or connection still has it
   open.
2. **Validates before replacing anything.** The backup is staged in a private
   temporary directory and verified with `PRAGMA quick_check`, required Quipu
   tables, migration checksums and schema compatibility. Non-Quipu files and
   backups from a **newer** schema version are rejected (upgrade Quipu first).
3. **Saves a pre-restore safety backup.** Unless `--no-backup` is passed, the
   current database is copied alongside as `<db>.pre-restore-<UTC>` (mode
   `0600`) before replacement. When restoring a `--include-secret-key` archive,
   any existing `secret.key` is also backed up as `secret.key.pre-restore-<UTC>`
   (mode `0600`); if `QUIPU_SECRET_KEY` is set in the environment, it still
   takes precedence over the restored file and `quipu restore` warns you.
4. **Swaps and rolls forward.** Stale `-wal` and `-shm` files are removed, the
   restored database is moved into place (`0600`), and any pending schema
   migrations for an older backup are applied automatically.
5. **Qdrant vector index.** SQLite stays the source of truth. When
   `index.backend = "qdrant"`, starting `quipu serve` reconciles Qdrant
   automatically (recreating missing collections/payload indexes and
   re-embedding missing or changed memories). Run `quipu reindex` (or
   `quipu reindex --force` to re-embed every memory) if you want to rebuild
   immediately.

**systemd:**

```bash
sudo systemctl stop quipu
sudo -u quipu QUIPU_HOME=/var/lib/quipu \
  quipu restore /var/backups/quipu/quipu-scheduled-20261201T030000Z.db.gz
# If secret.key was backed up separately and is missing, restore it to
# /var/lib/quipu/secret.key (owned by quipu, mode 0600).
sudo systemctl start quipu
sudo -u quipu QUIPU_HOME=/var/lib/quipu quipu doctor
# Optional with Qdrant (otherwise reconciles automatically on startup):
# sudo -u quipu QUIPU_HOME=/var/lib/quipu quipu reindex
```

**Docker / Compose:** stop the `quipu` service first, then run `quipu restore`
in a one-off container sharing the `quipu-data` volume:

```bash
cd deploy
docker compose stop quipu

# From a snapshot already in the volume (/data/backups):
docker compose run --rm --no-deps quipu \
  restore /data/backups/quipu-scheduled-20261201T030000Z.db.gz

# Or from a host directory mounted read-only (ensure uid 65532 can read the file):
# docker compose run --rm --no-deps -v /srv/quipu-backups:/backups:ro quipu \
#   restore /backups/quipu-20261201T030000Z.db.gz

docker compose start quipu
docker compose exec quipu quipu doctor
# Optional with Qdrant:
# docker compose exec quipu quipu reindex
```

### Upgrades

Rebuild or pull the new image and run `docker compose up -d` (or replace the
binary and restart `quipu` under systemd). Database migrations run automatically
at startup and only move forward. Before migrating, Quipu copies the database to
`quipu.db.bak-<schema version>-<UTC time>` in the data directory and keeps the
newest three copies. To see what an upgrade will do first, run the new binary
with `quipu migrate --dry-run`.

Downgrading is not supported: to roll back to an older version, stop the server,
restore the pre-upgrade backup using the **old** version's binary (or replace
`quipu.db` and remove `-wal`/`-shm` before starting the old binary — running
`quipu restore` with the new binary would re-apply the new migrations). Within
1.x, upgrades keep the REST API, MCP tools, CLI and configuration compatible;
see [compatibility](compatibility.md).

## Without containers

The same layout works with the release binary under systemd: run
`quipu serve` as a dedicated user with `QUIPU_HOME=/var/lib/quipu`,
`QUIPU_LISTEN=127.0.0.1:7737`, and the reverse proxy in front.
