# Contributing to Quipu

Thanks for your interest. Bug reports, harness compatibility notes, documentation fixes and pull requests are all welcome.

## Before you start

- For anything larger than a small fix, open an issue first so we can agree on the approach. The design document ([docs/design.md](docs/design.md), Chinese) and the [roadmap](docs/roadmap.md) explain what Quipu is trying to be and what is out of scope for now.
- Security problems: do **not** open a public issue; see [SECURITY.md](SECURITY.md).
- [CLAUDE.md](CLAUDE.md) describes the package layout, the extension points (REST modules, MCP tools, CLI commands, wiring) and the migration numbering. It is written for humans and coding agents alike; please read it before changing server code.

## Development setup

You need Go 1.25+ and, for the Web UI, Node.js 22+.

```sh
git clone https://github.com/evilgaoshu/quipu && cd quipu
make web build      # build the UI into internal/webui/dist, then bin/quipu (CGO_ENABLED=0)
make lint test      # gofmt check, go vet, go test -race
make web-test       # UI type-check and unit tests
```

`make build` without `make web` works too; the binary then serves a placeholder page instead of the UI.

Run a throwaway instance without touching your real data:

```sh
export QUIPU_HOME=$(mktemp -d)
bin/quipu init && bin/quipu serve
```

Tests must not use the network by default. Tests against a real model provider use the `live` build tag or an environment switch.

To check the release pipeline locally, install [GoReleaser](https://goreleaser.com) and [syft](https://github.com/anchore/syft) and run `make snapshot` (archives and checksums land in `dist/`).

## Pull requests

- Keep changes focused; add tests for new behaviour and bug fixes.
- `gofmt` and `go vet` must pass; CI runs them together with `go test -race`, a cross-compile matrix and the UI build.
- Database migrations are append-only: never edit a migration that is on `main`; add a new `NNNN_name.sql` in your work stream's number range (see CLAUDE.md).
- Code comments, identifiers, the README and user documentation are in English. Design documents under `docs/` are in Chinese.
- Never commit secrets, real session transcripts or personal data. Test fixtures use obviously fake keys.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/): `feat(hooks): ...`, `fix(search): ...`, `docs: ...`, `test: ...`, `chore: ...`. Release notes are generated from them, grouped by type, so write the subject for a user reading the changelog.

## Releases

Maintainers cut a release by pushing a `vX.Y.Z` tag on `main`; `.github/workflows/release.yml` runs GoReleaser, which builds the UI, cross-compiles, and publishes archives, `checksums.txt`, SBOMs and a cosign signature to GitHub Releases. Update `CHANGELOG.md` in the same change that prepares the release. After the release is published, add the version to `internal/store/testdata/released-versions.txt` and commit its upgrade fixture (`make upgrade-fixture RELEASE=x.y.z`); see [docs/compatibility.md](docs/compatibility.md).

Changes to public interfaces must keep the contract tests green: describe new REST endpoints in `docs/openapi.yaml`, then run `go test ./internal/contract -update` and commit the updated snapshots in `internal/contract/testdata/`. The documentation site is built with `make docs` (`site/docsgen`).

## License

By contributing you agree that your contributions are licensed under the [Apache License 2.0](LICENSE).
