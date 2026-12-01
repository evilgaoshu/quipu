# Compatibility and versioning

Quipu follows [Semantic Versioning](https://semver.org/). From 1.0 on, every 1.x release is backward compatible with the earlier 1.x releases for the public interfaces listed below: an agent, script, harness configuration or data directory that works with 1.y keeps working with any later 1.z. Breaking changes are only made in a new major version (2.0), and only after the feature was deprecated in at least one earlier minor release.

## What is covered

| Interface | Frozen for 1.x | Machine-checked by |
|---|---|---|
| **REST API** under `/v1`, and the OAuth authorization server for MCP clients (`/.well-known/oauth-*`, `/oauth/*`, except the sign-in and consent pages' HTML) | paths and methods, request fields and query parameters, response fields and their types, status codes, error `code` values, which routes need authentication, the documented headers (`Authorization`, `X-CSRF-Token`, `Quipu-Api-Version`, `X-Quipu-Redacted`, `Deprecation`, `Sunset`) | [`openapi.yaml`](openapi.yaml), compared with the registered routes and Go types on every change |
| **MCP tools** at `/mcp` | tool names, parameter names and types, which parameters are required, output fields | `internal/contract/testdata/mcp-tools.golden.json` |
| **CLI** | command and subcommand names, positional arguments, flag names, shorthands and types, exit status 0 on success and non-zero on failure, the fields of `--json` output | `internal/contract/testdata/cli-commands.golden.json` |
| **Configuration** | keys of `config.toml` and `client.toml`, the `QUIPU_*` environment variables and their meaning ([configuration reference](configuration.md)) | review |
| **Hook entry points** | `quipu hook <event>` as written into harness settings by `quipu install`, `POST /v1/hooks/{harness}` with the harness's own input and the `quipu` client field, and the hook output format; hooks installed by an earlier 1.x keep working without reinstalling | REST and CLI checks above |
| **Data directory** | the layout (`config.toml`, `quipu.db`, `secret.key`, `client.toml`), databases written by any earlier release from 0.1.0 on, and the `quipu-jsonl` export format (files exported by an earlier version import into a later one) | the upgrade test (below) |

The REST API version is `1`: every `/v1` response carries `Quipu-Api-Version: 1`, `GET /healthz` reports it as `api_version`, and `openapi.yaml` has `info.version: "1"`. A future incompatible API would be served under `/v2`, next to `/v1`, for at least one major version.

## What may change in a minor release

Additive changes, which existing clients must tolerate:

- new endpoints, MCP tools, CLI commands and subcommands;
- new optional request fields, query parameters, tool parameters and flags (a new parameter is never required);
- new fields in responses, tool outputs and `--json` output: **clients must ignore fields they do not know**;
- new values in open-ended response strings such as audit `action` names, review actions or extraction outcomes: **clients should treat unknown values as opaque** rather than fail;
- new configuration keys and environment variables, with defaults that keep the previous behaviour;
- new database migrations (applied automatically, see below).

Bug fixes may change behaviour that contradicts the documentation; security fixes may tighten validation or permissions. Both are called out in the [changelog](../CHANGELOG.md).

## What is not a public interface

These can change in any release without notice:

- Go packages under `internal/`. Quipu is a program, not a library; nothing in this module is importable API.
- The Web UI: its pages and routes under `/`, its HTML and CSS, and any undocumented endpoint or field it uses. Only what `openapi.yaml` describes is public.
- Human-readable output: CLI text without `--json`, log messages, the wording of error `message` values (the `code` is stable), help text.
- The database schema itself (tables, columns, indexes). Read and write data through the REST API, MCP or CLI; the guarantee is that Quipu opens and upgrades the file, not that its tables keep their shape.
- Ranking details: search scores, `signals`, the order of equally relevant results, and the text and format of the injected `<quipu-memories>` block, which is written for models.
- Prompts and the behaviour of automatic extraction, which improve with models.
- Features marked *experimental* or *untested* in the documentation, and pre-release builds.
- Releases before 1.0. Between 0.x minor versions the API, tools and configuration could change (called out under **Changed** in the changelog). Databases from 0.1.0 onward are upgraded like any other.

## Deprecation

Nothing public is removed or changed incompatibly within 1.x. When something is replaced, the old form keeps working and is deprecated:

1. **Marked in the interface.**
   - REST: the operation gets `deprecated: true` in `openapi.yaml`, and the route is registered with `api.Deprecated(...)`, so responses carry `Deprecation: @<unix time>` ([RFC 9745](https://www.rfc-editor.org/rfc/rfc9745)), `Sunset: <HTTP date>` ([RFC 8594](https://www.rfc-editor.org/rfc/rfc8594)) for the earliest removal, and `Link: <replacement>; rel="deprecation"`. A deprecated field is described as such in the schema.
   - MCP: the tool or parameter description starts with `Deprecated:` and names the replacement.
   - CLI: the command or flag uses cobra's `Deprecated` message, printed on every use.
   - Configuration: the old key or variable is still read and a warning is logged at startup.
2. **Logged.** The server logs a warning the first time a deprecated route is called in each process.
3. **Announced** in the changelog under **Deprecated**, with the replacement and the earliest version that may remove it.
4. **Kept** for at least one minor release after the announcement, and removed at the earliest in the next major version.

## Database migrations

The schema lives in `internal/store/migrations/NNNN_name.sql`. Migrations are applied in file-name order when any command opens the database (`quipu serve`, the CLI) and recorded in `schema_migrations` with a checksum. The rules:

- **Forward only.** Each release can open databases written by every earlier release from 0.1.0 on and upgrades them in place. Downgrading is not supported: an older binary must not be pointed at a database a newer one has migrated. To go back, restore the backup taken before the upgrade.
- **Released migrations are immutable.** Once a migration is in a release (in practice: merged to `main`), it is never edited; changes go into a new migration. Quipu refuses to start if an applied migration's checksum no longer matches.
- **Additive schema changes.** Migrations add tables, columns (nullable or with a default) and indexes. A column or table is never dropped or renamed in the same release that stops using it: first a release stops reading and writing it, and a later minor release drops it. Data is moved by a migration in the same transaction as the schema change.
- **Independent work streams.** Number ranges are allocated per work stream (see `CLAUDE.md`), branches merge in any order, so a migration only depends on the core range 0001–0009.
- **Automatic backup.** Before applying pending migrations to a database that already holds data, Quipu writes a consistent copy next to it with SQLite's `VACUUM INTO`: `quipu.db.bak-<schema version before the upgrade>-<UTC time>`, for example `quipu.db.bak-0040-20261130T081500Z`. The newest three copies are kept. If the backup cannot be written (for example the disk is full) the upgrade stops and the database is left untouched.
- **Look before you upgrade.** `quipu migrate --dry-run` lists the pending migrations without applying them; `quipu migrate` applies them explicitly (with the backup; `--no-backup` skips it if you made your own); `--json` prints the result for scripts. `quipu doctor` reports pending migrations and migrations the binary does not know (a sign the database was used by a newer version).

### The upgrade test

`internal/store/upgrade_test.go` proves the forward-migration guarantee for every release in `internal/store/testdata/released-versions.txt`:

1. `internal/store/testdata/upgrade/seed.sh` runs a **released** binary: `quipu init`, `quipu agent create`, then `quipu serve` and only public REST calls to create users, a team with members and an invitation, projects with bindings and settings, grants, memories with several versions (edits, archive, soft delete and restore, confirm, promotion), reviews (approved, rejected, pending) and a harness session with injections. It records the responses of about 35 `GET` requests made with the old binary in `manifest.json`.
2. The test opens a copy of that database with the current code (migrating it and checking the backup), then repeats every recorded `GET`: each field the old release returned must still be there with the same value (new fields are allowed). It signs in with the old password, authenticates with the old API key, writes, edits, approves, searches, continues the old session through the hook endpoint, calls an MCP tool, exports, and reopens the database to check that nothing is left to migrate.
3. The fixtures made by each release are committed (`internal/store/testdata/upgrade/v<version>/`, about 120 KB each), so `go test ./...` needs no network. The CI job `upgrade` additionally downloads each listed release from GitHub Releases (checking `checksums.txt`), seeds a fresh fixture with it and runs the test again.

**When cutting a release** (maintainers): after the release is published, add its version to `released-versions.txt` and commit the fixture made from the published binary:

```sh
make upgrade-fixture RELEASE=1.2.0   # downloads v1.2.0, runs seed.sh, writes internal/store/testdata/upgrade/v1.2.0/
go test ./internal/store -run TestUpgradeFromReleasedVersions
```

Never remove a version from the list.

## Keeping the interfaces in sync

The tests in `internal/contract` fail when the code and the recorded interfaces disagree:

- `TestRESTRoutesMatchOpenAPI` enumerates every route registered under `/v1`, `/oauth/` and `/.well-known/` (and `/healthz`; routes marked `api.Internal()`, such as the sign-in page and its stylesheet, are skipped) and compares it with `docs/openapi.yaml` in both directions, including whether it needs authentication (`security: []` marks public operations) and whether it is deprecated. `TestOpenAPISchemasMatchGoTypes` compares the properties of the component schemas with the JSON fields of the Go types that produce them.
- `TestRESTRoutesGolden`, `TestMCPToolsGolden` and `TestCLICommandTreeGolden` compare the route list, the MCP tools (names, input and output schemas) and the CLI command tree (commands, usage, flags) with the files in `internal/contract/testdata/`.

When you add an endpoint, a tool, a command or a flag:

1. Describe new REST operations and schemas in `docs/openapi.yaml` (and in `docs/api.md`, the design-level contract).
2. Run `go test ./internal/contract -update` (or `make contract UPDATE=1`) and commit the updated golden files with the change, so the review shows the interface diff.

Removing or renaming a route, tool, tool parameter, command or flag, making a parameter required or changing a type is reported as a breaking change and fails even with `-update`. Deprecate instead. Only a new major version sets `QUIPU_ALLOW_BREAKING=1` to record such changes.
