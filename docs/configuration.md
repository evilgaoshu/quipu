# Configuration reference

Quipu reads its settings from three places; later ones win:

1. built-in defaults,
2. `config.toml` in the data directory (or the file given with `--config`),
3. `QUIPU_*` environment variables.

Model provider settings saved in the **Web UI** (Settings → Providers) or by `quipu init` are stored in the database and replace the `[llm]` / `[embedding]` file settings of the same kind (see [Providers](#providers)).

`quipu init` writes a commented `config.toml` (mode 0600). Unknown keys are reported as warnings when the server starts, so typos do not go unnoticed. Durations are Go duration strings such as `"5s"`, `"30m"` or `"168h"`.

`quipu doctor` prints the effective configuration's health: database, migrations, backups, providers (with a live connectivity test), the vector index, hooks and the running server.

## Data directory

| | |
|---|---|
| Location | `--home DIR`, else `$QUIPU_HOME`, else `~/.quipu` |
| `config.toml` | this file (mode 0600) |
| `quipu.db` (+ `-wal`, `-shm`) | SQLite database: memories, versions, users, agents, keys (hashed), grants, sessions, audit log, provider settings |
| `secret.key` | master key that encrypts provider API keys and 2FA secrets stored in the database (generated on first use, mode 0600; or set `QUIPU_SECRET_KEY`) |
| `backups/` | default directory (`[backup].dir`, mode 0700) for `quipu backup` and scheduled snapshots (mode 0600 files) |
| `backup-status.json` | last backup attempt and outcome read by `quipu doctor` (mode 0600) |
| `client.toml` | hook client settings written by `quipu install` (server URL and per-harness API keys, mode 0600) |
| `hook.log` | hook client errors |
| `install/*.json` | what `quipu install` changed, so that `quipu uninstall` removes exactly that |

Use `quipu backup` (or scheduled snapshots under `[backup]`) for online-safe SQLite backups and back up `secret.key` (or `QUIPU_SECRET_KEY`) separately, or use `quipu export` for a portable JSONL copy (see [deploy.md](deploy.md#backups-and-upgrades)). Without `secret.key`, stored provider API keys and 2FA secrets cannot be decrypted and have to be set up again.

## Settings

### `[server]`

| Key | Env | Default | Meaning |
|---|---|---|---|
| `listen` | `QUIPU_LISTEN` | `127.0.0.1:7737` | Address `quipu serve` listens on. Loopback only by default; use `0.0.0.0:7737` only behind a TLS reverse proxy or in a container. Also the default target for `quipu healthcheck` (wildcard hosts rewrite to loopback; pass `--public` to probe `public_url`). |
| `public_url` | `QUIPU_PUBLIC_URL` | | Externally visible base URL, e.g. `https://memory.example.com`. Used in the startup summary, by `quipu install` for the MCP and hook URLs, to mark session cookies `Secure` when it is `https`, and as the OAuth issuer and MCP resource identifier (`<public_url>/mcp`); set it on any server reached through a proxy or a public name. |
| `shutdown_timeout` | `QUIPU_SHUTDOWN_TIMEOUT` | `10s` | Grace period for in-flight requests and background jobs on shutdown. |
| `trusted_proxies` | `QUIPU_TRUSTED_PROXIES` (comma-separated) | `[]` | Reverse proxies (CIDR prefixes or addresses, e.g. `["127.0.0.1", "::1"]`) whose forwarding header is believed. Only when the TCP peer is one of them is the client address taken from `client_ip_header`, read right to left and skipping trusted proxies. Used by the login, OAuth token and client registration rate limits and the audit log. Empty: forwarding headers are ignored and the peer is the client. See [deploy.md](deploy.md#reverse-proxy-and-tls). |
| `client_ip_header` | `QUIPU_CLIENT_IP_HEADER` | `X-Forwarded-For` | Header trusted proxies put the client address in: `X-Forwarded-For`, `Forwarded` (RFC 7239) or `X-Real-IP`. Pick the one your proxy sets itself; a header the proxy passes through unchanged is client-controlled. |
| `read_timeout` | `QUIPU_READ_TIMEOUT` | `30s` | Time a client has to send a request body after its headers; then 408 `request_timeout`. Responses (MCP streams, exports) are not limited. `0` disables it. |
| `import_read_timeout` | `QUIPU_IMPORT_READ_TIMEOUT` | `10m` | `read_timeout` for `POST /v1/import`, whose body may be up to 64 MiB. `0` disables it. |

### `[database]`

| Key | Env | Default | Meaning |
|---|---|---|---|
| `path` | `QUIPU_DB_PATH` | `quipu.db` | SQLite file; relative paths are resolved against the data directory. |
| `busy_timeout` | `QUIPU_DB_BUSY_TIMEOUT` | `5s` | SQLite `busy_timeout`. |

### `[log]`

| Key | Env | Default | Meaning |
|---|---|---|---|
| `level` | `QUIPU_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `format` | `QUIPU_LOG_FORMAT` | `text` | `text` or `json`. Logs go to standard error. |

### `[llm]`

The chat model used to extract memories from sessions. Leave `provider` empty to disable automatic extraction (sessions are still recorded).

| Key | Env | Default | Meaning |
|---|---|---|---|
| `provider` | `QUIPU_LLM_PROVIDER` | | `openai` (any OpenAI-compatible API: OpenAI, DeepSeek, OpenRouter, Ollama, vLLM, gateways) or `gemini` (Gemini native API). |
| `base_url` | `QUIPU_LLM_BASE_URL` | `https://api.openai.com` / `https://generativelanguage.googleapis.com` | API base URL. A trailing `/v1` (or `/v1beta` for Gemini) is accepted. |
| `api_key` | `QUIPU_LLM_API_KEY` | | API key. Prefer the environment variable or the Web UI over writing it into the file. Optional for `localhost` endpoints. |
| `model` | `QUIPU_LLM_MODEL` | | Model name. Required when `provider` is set. |
| `max_tokens` | `QUIPU_LLM_MAX_TOKENS` | `4096` | Default output budget per call. Thinking models spend part of it on reasoning; do not go below 4096 for them. |
| `timeout` | `QUIPU_LLM_TIMEOUT` | `120s` | Per-request timeout. |

### `[embedding]`

The embedding model used for semantic search and injection. Leave `provider` empty for keyword-only (SQLite FTS5) search; that is a supported mode, not an error. Changing the model or dimension creates a new index space and re-embeds memories in the background.

| Key | Env | Default | Meaning |
|---|---|---|---|
| `provider` | `QUIPU_EMBEDDING_PROVIDER` | | `openai` or `gemini`, as above. |
| `base_url` | `QUIPU_EMBEDDING_BASE_URL` | as for `[llm]` | API base URL. |
| `api_key` | `QUIPU_EMBEDDING_API_KEY` | | API key. |
| `model` | `QUIPU_EMBEDDING_MODEL` | | Model name, e.g. `text-embedding-3-small` or `gemini-embedding-001`. |
| `dim` | `QUIPU_EMBEDDING_DIM` | known per model; `768` for Gemini | Vector dimension. Required for models Quipu does not know. Gemini models are asked for this many dimensions (`outputDimensionality`). |
| `timeout` | `QUIPU_EMBEDDING_TIMEOUT` | `30s` | Per-request timeout. |

### `[index]`

| Key | Env | Default | Meaning |
|---|---|---|---|
| `backend` | `QUIPU_INDEX_BACKEND` | `sqlite` | Vector index. `sqlite` stores float32 vectors in the database and searches them in process (target: up to about 100 000 memories). `qdrant` stores them in a Qdrant server; the database stays the source of truth (see [deploy.md](deploy.md#qdrant)). |
| `qdrant_url` | `QUIPU_QDRANT_URL` | | Qdrant REST URL, e.g. `http://127.0.0.1:6333`. Required with `backend = "qdrant"`. With `backend = "sqlite"` it is only read to copy vectors back from Qdrant. |
| `qdrant_api_key` | `QUIPU_QDRANT_API_KEY` | | Sent as the `api-key` header. Prefer the environment variable. |
| `qdrant_collection_prefix` | `QUIPU_QDRANT_COLLECTION_PREFIX` | `quipu` | Collections are named `<prefix>__<provider>_<model>__<dim>`, one per embedding model. Use different prefixes for instances sharing one Qdrant. |
| `qdrant_hnsw_ef` | `QUIPU_QDRANT_HNSW_EF` | `0` (auto) | Qdrant per-query `params.hnsw_ef` for HNSW searches. `0` leaves broad searches at Qdrant's default and automatically raises `hnsw_ef` (to at least `512` or `4 * candidates`) on narrowed filtered HNSW searches. Set a positive integer (e.g. `256`) to send a fixed `hnsw_ef` on all HNSW searches. |
| `qdrant_exact_threshold` | `QUIPU_QDRANT_EXACT_THRESHOLD` | `10000` | Switch narrowed filtered Qdrant searches to exact scan (`params.exact = true`) when the filtered projects hold at most this many vectors, avoiding HNSW recall loss on narrow filters without slowing down broad searches. `0` disables exact fallback (always use HNSW). |

`sqlite` stays the default; `qdrant` is the recommended backend for team and server deployments (the default Compose file uses it). Switching from `sqlite` to `qdrant` uploads the vectors already stored in the database. Switching back copies them from Qdrant into the database as long as `qdrant_url` is still set; without it they are re-embedded in the background. Neither direction re-embeds vectors that exist (see [moving vectors](deploy.md#moving-vectors-between-sqlite-and-qdrant)). Vectors missing in Qdrant (lost volume) are detected at start-up and re-embedded. `quipu doctor` checks the Qdrant server and collections.

### `[search]`

Hybrid retrieval: keyword (SQLite FTS5 OR+BM25, or Qdrant sparse vectors with IDF on sparse-enabled Qdrant collections) and dense vector results fused with score-aware reciprocal rank fusion.

| Key | Env | Default | Meaning |
|---|---|---|---|
| `rrf_k` | `QUIPU_SEARCH_RRF_K` | `60` | RRF constant. |
| `vector_weight` | `QUIPU_SEARCH_VECTOR_WEIGHT` | `1` | Weight of the vector results. |
| `fts_weight` | `QUIPU_SEARCH_FTS_WEIGHT` | `0.5` | Weight of the keyword results. |
| `fts_mode` | `QUIPU_SEARCH_FTS_MODE` | `or` | Keyword matching mode in hybrid search: `or` (default, stopword-filtered OR+BM25 with compound identifier phrases; uses Qdrant sparse+IDF when available) or `and` (legacy v1.0 AND-only SQLite FTS5 behavior). |
| `candidates` | `QUIPU_SEARCH_CANDIDATES` | `50` | Results taken from each side before fusion. |
| `query_timeout` | `QUIPU_SEARCH_QUERY_TIMEOUT` | `5s` | Limit for embedding the query; on timeout the search uses keywords only. |

### `[auth]`

Web UI sessions and sensitive-operation step-up re-authentication. Agents (API keys and OAuth access tokens) are not users and are unaffected by Web session timeouts or step-up re-authentication.

| Key | Env | Default | Meaning |
|---|---|---|---|
| `session_idle` | `QUIPU_SESSION_IDLE` | `168h` (7 days) | Sliding idle timeout (at least `1m`). |
| `session_max_age` | `QUIPU_SESSION_MAX_AGE` | `720h` (30 days) | Absolute lifetime; must be at least `session_idle`. |
| `cookie_secure` | `QUIPU_COOKIE_SECURE` | `false` | Always set `Secure` on the session cookie. It is set automatically for HTTPS requests, `X-Forwarded-Proto: https` and an `https` `public_url`. |
| `reauth_window` | `QUIPU_REAUTH_WINDOW` | `10m` | How long a Web sign-in or `POST /v1/auth/reauth` unlocks sensitive operations (provider settings, user and role management, others' 2FA/security/session settings, export, creating agent API keys, OAuth authorization management, team invitations). Must be at least `1s`. Does not apply to agents. |

### `[oauth]`

The built-in OAuth 2.1 authorization server for MCP clients (see [harness setup](harness-setup.md#oauth)). The issuer and the MCP resource identifier come from `server.public_url` (or the request's `Host` when it is empty).

| Key | Env | Default | Meaning |
|---|---|---|---|
| `enabled` | `QUIPU_OAUTH_ENABLED` | `true` | Serve the OAuth endpoints and accept OAuth access tokens at `/mcp`. When `false`, `/mcp` takes API keys only. |
| `dynamic_registration` | `QUIPU_OAUTH_DYNAMIC_REGISTRATION` | `true` | Allow Dynamic Client Registration (`POST /oauth/register`). |
| `registration_rate` | `QUIPU_OAUTH_REGISTRATION_RATE` | `10` | Registrations per client IP per hour. |
| `client_metadata_documents` | `QUIPU_OAUTH_CLIENT_METADATA_DOCUMENTS` | `true` | Accept `https://` URLs as `client_id` and fetch the client's metadata from them (never from private or loopback addresses). |
| `access_token_ttl` | `QUIPU_OAUTH_ACCESS_TOKEN_TTL` | `1h` | Access token lifetime (`1m` to `24h`). |
| `refresh_token_ttl` | `QUIPU_OAUTH_REFRESH_TOKEN_TTL` | `2160h` (90 days) | How long a refresh token stays valid unused; each refresh rotates it. |

### `[capture]`

Session capture from harness hooks and automatic extraction.

| Key | Env | Default | Meaning |
|---|---|---|---|
| `retain` | `QUIPU_CAPTURE_RETAIN` | `days` | `days`: keep redacted session fragments for `retain_days`. `none`: delete them as soon as they are extracted; only the memories and their redacted evidence remain. Skill arguments follow the same rule: they are not stored under `none` and are cleared after `retain_days`; skill names and use counts are kept. Rule file snapshots (see [Rule file snapshots](#rule-file-snapshots)) are likewise not stored under `none` and are deleted after `retain_days`. |
| `retain_days` | `QUIPU_CAPTURE_RETAIN_DAYS` | `7` | Retention of raw fragments. |
| `tools` | `QUIPU_CAPTURE_TOOLS` | `truncated` | **Experimental (may change in 1.x).** Tool message capture policy enforced server-side before storage: `truncated` (keep tool calls and outputs truncated to 200+400 head+tail chars), `essential` (keep tool calls, failed outputs, and outputs whose outcome is unknown; drop successful tool outputs), or `none` (do not record tool messages). |
| `summaries` | `QUIPU_CAPTURE_SUMMARIES` | `false` | **Experimental (may change in 1.x).** Keep a rolling summary of each session: after the memories of a chunk are extracted, a second LLM call (by the server, or by the client worker in client mode) updates it, which costs additional tokens. Off by default until its quality evaluation passes. While off, no summary is requested or stored and existing summaries are left as they are. |
| `extractor` | `QUIPU_CAPTURE_EXTRACTOR` | `server` | **Experimental (may change in 1.x).** Where extraction LLM calls run: `server` (configured platform LLM), `auto` (server if a platform LLM is configured, otherwise local client worker), or `client` (always local client worker via `quipu extract-worker`). |
| `client_lease` | `QUIPU_CAPTURE_CLIENT_LEASE` | `5m` | **Experimental (may change in 1.x).** Lease duration for client extraction claims before another worker may reclaim the chunk. |
| `extract_tokens` | `QUIPU_CAPTURE_EXTRACT_TOKENS` | `8000` | Extract at the end of a turn once this many unextracted tokens have accumulated (compaction and session end always trigger extraction). |
| `idle_timeout` | `QUIPU_CAPTURE_IDLE_TIMEOUT` | `30m` | Close and extract sessions that stopped reporting. |
| `chunk_tokens` | `QUIPU_CAPTURE_CHUNK_TOKENS` | `12000` | Transcript size of one extraction call. |
| `extract_max_tokens` | `QUIPU_CAPTURE_EXTRACT_MAX_TOKENS` | `8192` | LLM output budget per extraction call. |
| `dedupe_threshold` | `QUIPU_CAPTURE_DEDUPE_THRESHOLD` | `0.92` | Cosine similarity above which an extracted memory is dropped as a duplicate. |
| `conflict_threshold` | `QUIPU_CAPTURE_CONFLICT_THRESHOLD` | `0.85` | Similarity above which an existing memory is treated as a possible conflict; both go to review. |

Whether extraction stores memories directly, sends them to review or is off is a per-project setting (`extraction`), as are the injection budgets; see the Web UI or `PUT /v1/projects/{id}/settings`.

### `[inject]`

| Key | Env | Default | Meaning |
|---|---|---|---|
| `max_chars` | `QUIPU_INJECT_MAX_CHARS` | `6000` | Hard cap per injection in characters, whatever the token budget. |
| `min_score` | `QUIPU_INJECT_MIN_SCORE` | `0.66` | Minimum similarity between a prompt and an `auto` memory for prompt-time injection. |
| `prompt_timeout` | `QUIPU_INJECT_PROMPT_TIMEOUT` | `1.5s` | Retrieval limit for prompt injection; then keyword results only. |
| `min_prompt_chars` | `QUIPU_INJECT_MIN_PROMPT_CHARS` | `4` | Skip prompt injection for very short prompts ("ok", "yes"). |

Per-project injection budgets, review policies, poisoning defense and memory decay are project settings, not `config.toml` keys: change them in the Web UI or with `PUT /v1/projects/{id}/settings` (see [api.md](api.md)). Poisoning defense (`poison_defense = review | warn | off`, default `review` for both personal and team projects) scans agent writes and automatic extractions with rule-based checks; under `review` flagged writes are never silently dropped and instead go to the human review queue with audit metadata, while `warn` logs and surfaces `X-Quipu-Poison-Flags` without forcing review. Decay (`decay = off | flag | demote`, `decay_days`, default `flag` after 90 days) marks `auto` memories that have not been used or edited for that long as *stale*; with `demote` a daily job switches stale agent-written memories to `manual` (versioned and restorable). Human-confirmed memories are never demoted automatically.

### `[backup]`

Automatic online-safe SQLite snapshots taken by `quipu serve`, and the default output directory for `quipu backup`. Scheduled snapshots use SQLite `VACUUM INTO` (safe while serving traffic) and **never** include `secret.key`.

| Key | Type | Env | Default | Meaning |
|---|---|---|---|---|
| `schedule` | string | `QUIPU_BACKUP_SCHEDULE` | `""` | Snapshot schedule while `quipu serve` is running. Empty, `off` or `none` disables scheduled snapshots. Active values: `daily` (03:00 UTC), `hourly`, a 24-hour UTC clock time `HH:MM` (e.g. `02:30`), or a Go duration `>= 1m` (e.g. `12h`, `24h`). |
| `dir` | string | `QUIPU_BACKUP_DIR` | `backups` | Directory where scheduled snapshots and `quipu backup` (without `--out`) write files. Relative paths are resolved against the data directory (`QUIPU_HOME`). Created with mode `0700`; snapshot files are written atomically with mode `0600`. |
| `keep` | integer | `QUIPU_BACKUP_KEEP` | `7` | Number of scheduled snapshots (`quipu-scheduled-*.db` / `.db.gz`) kept after each successful run (`>= 0`). `0` keeps all snapshots. Manual backups and other files in `dir` are never pruned. |
| `compress` | boolean | `QUIPU_BACKUP_COMPRESS` | `true` | Gzip-compress scheduled snapshots as `.db.gz`. Set `false` for uncompressed `.db` files. Manual `quipu backup` defaults to uncompressed unless `--gzip` is passed. |

Each scheduled run writes its result to `<home>/backup-status.json` (read by `quipu doctor`), logs completion or errors to standard error (`component=backup`), and appends an audit log entry (`backup.scheduled_succeeded` or `backup.scheduled_failed`, actor `system/backup`).

Example:

```toml
[backup]
schedule = "daily"     # 03:00 UTC; or "02:30", "hourly", "12h", "off"
dir = "backups"        # relative to QUIPU_HOME, or an absolute path
keep = 7               # keep the 7 newest scheduled snapshots (0 = keep all)
compress = true        # write .db.gz files
```

See [deploy.md](deploy.md#backups-and-upgrades) for manual `quipu backup` / `quipu restore`, `secret.key` handling, and systemd / container deployment examples.

### `[demo]`

Public demo mode for read-only account/instance evaluation deployments. Disabled by default (`enabled = false`).

| Key | Type | Env | Default | Meaning |
|---|---|---|---|---|
| `enabled` | boolean | `QUIPU_DEMO_ENABLED` | `false` | Turn on public demo mode. Exposes banner copy and optional display credentials on `GET /v1/demo` and rejects restricted mutations with HTTP 403 (`demo_restricted`, or OAuth `access_denied` on `POST /oauth/register`). |
| `banner_en` | string | `QUIPU_DEMO_BANNER_EN` | `This is a live demo — data resets every hour.` | English banner text shown across the Web UI when `enabled = true`. |
| `banner_zh` | string | `QUIPU_DEMO_BANNER_ZH` | `这是演示站，数据每小时清空` | Chinese banner text shown across the Web UI when `enabled = true`. |
| `username` | string | `QUIPU_DEMO_USERNAME` | `""` | Optional public demo username displayed on the Web UI banner and login screen when `enabled = true`. Omitted from `GET /v1/demo` when empty or when `enabled = false`. |
| `password` | string | `QUIPU_DEMO_PASSWORD` | `""` | Optional public demo password displayed alongside `username` when `enabled = true`. Never returned when `enabled = false`. |

When `demo.enabled = true`, the server rejects password changes (`POST /v1/auth/password`, `POST /v1/users/{id}/password`), two-factor authentication management (`POST /v1/auth/2fa/*`, `DELETE /v1/users/{id}/2fa`), API/agent key creation and revocation (`POST /v1/agents/{id}/keys`, `DELETE /v1/agents/{id}/keys/{key_id}`, `POST /oauth/agent-key`), provider/security settings changes and index rebuilds (`PUT /v1/settings/providers`, `POST /v1/settings/providers/test`, `PUT /v1/settings/security`, `POST /v1/index/rebuild`), data export (`GET /v1/export`), invitations and user creation (`POST`/`DELETE /v1/teams/{id}/invites*`, `GET /v1/invites/{code}`, `POST /v1/invites/accept`, `POST /v1/invites/signup`, `POST /v1/users`), and OAuth dynamic client registration (`POST /oauth/register`, and omits `registration_endpoint` from `/.well-known/oauth-authorization-server`). Because the demo account is shared, revoking other sessions (`DELETE /v1/auth/sessions`, `DELETE /v1/auth/sessions/{id}` for anything but the current session), profile edits (`PATCH /v1/users/{id}`) and imports (`POST /v1/import`) are also refused; for non-administrators `GET /v1/auth/sessions` returns empty `ip` / `user_agent` and `GET /v1/audit` omits `meta.ip`, `meta.user_agent` and `meta.forwarded_for`, so visitors cannot see each other's addresses; and failed sign-ins for `username` are only rate limited per client IP, not per username, so one client cannot lock every visitor out (set `server.trusted_proxies` behind a proxy). Run initial seeding before turning `demo.enabled = true`.

**Known limitations.** Demo mode does not make the instance read-only. Anyone signed in to the shared demo account can create, edit, archive and delete memories, projects, teams, agents, grants and reviews. Whatever they write, offensive text included, stays visible to every other visitor until the data is next reset. Run demo instances only with a scheduled reset that restores a clean snapshot (hourly for demo.quipumem.com).

### `[client]`

Used by CLI commands that talk to a running server (`quipu doctor`, `quipu install`).

| Key | Env | Default | Meaning |
|---|---|---|---|
| `server_url` | `QUIPU_SERVER_URL` | `public_url`, else the listen address | Server URL. |
| `api_key` | `QUIPU_API_KEY` | | API key `quipu doctor` uses to check authentication. |
| `timeout` | `QUIPU_CLIENT_TIMEOUT` | `2s` | Reserved; the hook client uses the timeouts in `client.toml`. |

## Providers

The LLM and embedding settings of each kind come from **one** source:

- If a provider was saved in the Web UI or by `quipu init`, that stored setting is used (`source: database` in the Web UI and `quipu doctor`). Its API key is encrypted with `secret.key`. If it has no key, `api_key` from the file or environment is used.
- Otherwise `[llm]` / `[embedding]` from the file and `QUIPU_*` variables (`source: config`).

Changes in the Web UI take effect immediately, without a restart. Use the **Test** button or `quipu doctor` to check connectivity.

Examples:

```toml
# OpenAI
[llm]
provider = "openai"
model = "gpt-4.1-mini"
[embedding]
provider = "openai"
model = "text-embedding-3-small"   # 1536 dimensions
# keys: QUIPU_LLM_API_KEY / QUIPU_EMBEDDING_API_KEY

# Gemini
[llm]
provider = "gemini"
model = "gemini-2.5-flash"
[embedding]
provider = "gemini"
model = "gemini-embedding-001"     # 768 dimensions by default

# Local Ollama (OpenAI-compatible, no key needed on localhost)
[embedding]
provider = "openai"
base_url = "http://localhost:11434"
model = "nomic-embed-text"
dim = 768
```

The model names are examples; use any chat or embedding model your provider offers.

## `quipu init` options

`quipu init` is interactive in a terminal and fully scriptable otherwise. Flags and variables:

| Flag | Env | Meaning |
|---|---|---|
| `--username` | | Admin username (default: your OS user name, or `admin`). |
| `--password-stdin` | `QUIPU_ADMIN_PASSWORD`, `QUIPU_ADMIN_PASSWORD_FILE` | Admin Web login password (at least 8 characters). The variables are only applied while the admin has no password. |
| `--temporary-password` | `QUIPU_ADMIN_PASSWORD_TEMPORARY` | Require the admin to change that password at the first Web sign-in (default true). |
| `--provider` | `QUIPU_INIT_PROVIDER` | `openai`, `gemini` or `none`. |
| `--base-url` | `QUIPU_INIT_BASE_URL` | Provider base URL. |
| | `QUIPU_INIT_API_KEY` | Provider API key (environment only, so it does not end up in your shell history). |
| `--llm-model` | `QUIPU_INIT_LLM_MODEL` | Chat model for extraction. |
| `--embedding-model` | `QUIPU_INIT_EMBEDDING_MODEL` | Embedding model. |
| `--embedding-dim` | | Embedding dimension for models Quipu does not know. |
| `--skip-provider-test` | | Do not call the provider once after saving. |
| `--extractor` | `QUIPU_INIT_EXTRACTOR` | **Experimental (may change in 1.x).** Write `[capture].extractor` (`server`, `auto`, or `client`) to `config.toml`. In interactive mode, choosing `--provider none` (or `none` at the prompt) while `claude` or `codex` is on `PATH` offers to set `extractor = "auto"` (default yes); non-interactive runs keep the global default `server` unless `--extractor` is passed. |
| `--service` | `QUIPU_INIT_SERVICE` | **Experimental (may change in 1.x).** Install and start Quipu as a background user service (`systemd` on Linux, `launchd` on macOS), reusing `quipu service install`. In interactive mode, `quipu init` asks at the end (default yes); non-interactive runs skip it unless `--service` / `QUIPU_INIT_SERVICE=true` is set. |
| `--non-interactive` | | Never prompt. |

```sh
# Zero-key personal setup (uses local Claude Code / Codex CLI; Experimental)
quipu init --non-interactive --provider none --extractor auto

# Platform provider
QUIPU_ADMIN_PASSWORD='...' QUIPU_INIT_API_KEY='...' \
  quipu init --non-interactive --provider openai \
    --llm-model gpt-4.1-mini --embedding-model text-embedding-3-small
```

## Other environment variables

| Variable | Used by | Meaning |
|---|---|---|
| `QUIPU_HOME` | all commands | Data directory (default `~/.quipu`). |
| `QUIPU_SECRET_KEY` | server | Master key for stored provider API keys: 32 bytes, base64 or hex. Overrides `secret.key`; useful when the data directory is on a shared volume. Changing it makes stored keys unreadable. |
| `QUIPU_INIT` | `quipu serve` | `1` or `true`: initialise the data directory on start if needed (same as `serve --init`; set in the container image). |
| `QUIPU_ADMIN_USER` | `quipu serve --init` | Admin username for container setups (default `admin`). |
| `QUIPU_ADMIN_PASSWORD`, `QUIPU_ADMIN_PASSWORD_FILE` | `quipu init`, `quipu serve --init` | Admin password, applied only while the admin has none. |
| `QUIPU_ADMIN_PASSWORD_TEMPORARY` | `quipu init`, `quipu serve --init` | `false` keeps the admin password from standard input or the variables above; by default it must be changed at the first Web sign-in (`quipu init --temporary-password`). |
| `QUIPU_API_KEY` | harnesses, hook client, `quipu mcp stdio` | Agent API key override. Local `claude-code` and `codex` installs read `client.toml` via `quipu hook` and `quipu mcp stdio` without needing `QUIPU_API_KEY`; `--mcp-auth key`, `--hook-mode http`, and other harnesses read it from the environment. |
| `QUIPU_URL`, `QUIPU_SERVER_URL` | hook client, Claude Code plugin | Server URL (default `http://127.0.0.1:7737`). |
| `QUIPU_PROFILE` | hook client, `quipu install` | Use this `client.toml` profile instead of the current one. |
| `QUIPU_HOOK_TIMEOUT` | hook client | One timeout for every hook call (defaults: 2 s for injection, 5 s for reporting). |
| `QUIPU_HOOK_LOG` | hook client | `debug` also logs every call with its latency to `hook.log`. |
| `QUIPU_HOOK_DISABLE` | hook client | `1` or `true`: exit 0 immediately without talking to the server. Set automatically on headless client extraction subprocesses to prevent recursion. |
| `QUIPU_EXTRACT_WORKER_DISABLE` | hook client | **Experimental (may change in 1.x).** `1` or `true`: do not spawn detached `quipu extract-worker` when the server signals `extract_client_pending`. |
| `QUIPU_EXTRACT_HARNESS` | `quipu extract-worker` | **Experimental (may change in 1.x).** Override local harness CLI (`claude-code` or `codex`). |
| `QUIPU_EXTRACT_MODEL` | `quipu extract-worker` | **Experimental (may change in 1.x).** Override model passed to the local harness CLI (default `haiku` for `claude-code`). |
| `QUIPU_CAPTURE_USER_RULES` | hook client | Opt into snapshotting `~/.claude/CLAUDE.md` at `Stop` time (`1`/`true`/`yes`, default `false`). |

## Rule file snapshots

**Experimental (may change in 1.x).** At `Stop`, the hook client uploads the repository's `CLAUDE.md`, `AGENTS.md` and `.cursor/rules/*.mdc` so that a session can be traced back to the rules in effect. This is on by default for projects with automatic capture enabled.

- Files are redacted on the client and again on the server, and are stored per user. Only changed files are sent, after the messages and in a separate request, so a failed upload never affects the transcript.
- Limits: 128 KiB per file, 32 files, 256 KiB per `Stop` (the rest follow on later stops).
- `~/.claude/CLAUDE.md` is never uploaded unless `QUIPU_CAPTURE_USER_RULES` or `capture_user_rules` is set. Nothing is collected when the repository contains your home directory (a dotfiles repository) or lies inside `~/.claude`, `~/.codex`, `~/.cursor` or `~/.gemini`. Links that lead into those directories, files that your user-level instructions link to, and links out of the repository or to anything but a `.md`/`.mdc` file are skipped.
- To turn it off, disable automatic capture for the project or set `[capture] retain = "none"`; the server then stores no snapshots, and the client retries at most once an hour.

## `client.toml`

Written by `quipu install --create-agent` or `--api-key` (mode 0600):

```toml
server_url = "http://127.0.0.1:7737"
api_key = "qp_..."            # fallback key
inject_timeout = "2s"         # optional
report_timeout = "5s"         # optional
# extract_harness = "claude-code"  # Experimental (may change in 1.x): claude-code | codex
# extract_model = "haiku"          # Experimental (may change in 1.x)
# capture_user_rules = false       # opt into snapshotting ~/.claude/CLAUDE.md on Stop

[keys]                        # one key per harness, so each reports as its own agent
claude-code = "qp_..."
codex = "qp_..."
```

`QUIPU_URL` / `QUIPU_SERVER_URL` and `QUIPU_API_KEY` override it.

`quipu login <url>` adds **profiles**, one per server, and selects the current one:

```toml
profile = "quipu.example.com"         # current profile; QUIPU_PROFILE overrides it

[profiles."quipu.example.com"]
server_url = "https://quipu.example.com"
api_key = "qp_..."                    # this machine's agent key (from quipu login)
agent_id = "01J..."                   # informational
agent_name = "laptop"
username = "alice"
logged_in = "2026-11-30T10:00:00Z"

[profiles."quipu.example.com".keys]   # per-harness keys, as [keys] above
codex = "qp_..."
```

When a profile is current, its `server_url`, `api_key` and `keys` replace the top-level ones for the hook client and `quipu install`; `quipu install --create-agent`/`--api-key` store the key in the current profile. `quipu profile list`, `quipu profile use <name>` and `quipu logout` manage them.

**Weekly health check (recommended):** run `quipu report usage --since 7d` (Experimental) once a week from any logged-in machine—and `quipu doctor` on the server—to catch silent transcript parser drift, skipped extractions (such as a missing LLM provider), review queue buildup, and injection noise early.
