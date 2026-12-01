# Contributing to Quipu

Thanks for your interest in Quipu. Every kind of contribution is welcome — bug reports, feature ideas, harness compatibility notes, documentation fixes, pull request reviews, tests and code.

## Before you start

- For anything larger than a small fix, open an [issue](https://github.com/evilgaoshu/quipu/issues) first so we can agree on the approach. The design document ([docs/design.md](docs/design.md), Chinese) and the [roadmap](docs/roadmap.md) explain what Quipu is trying to be and what is out of scope for now.
- Security problems: do **not** open a public issue; see [SECURITY.md](SECURITY.md).
- [CLAUDE.md](CLAUDE.md) describes the package layout, the extension points (REST modules, MCP tools, CLI commands, wiring) and the migration numbering. It is written for humans and coding agents alike; please read it before changing server code.

## Reporting bugs and filing issues

You do not need to write code to make a meaningful contribution:

- **Bug reports**: Open an [issue](https://github.com/evilgaoshu/quipu/issues) with your Quipu version (`quipu version`), OS and architecture, coding harness (if relevant, e.g. Claude Code, Codex CLI, Gemini CLI, Cursor, Antigravity), steps to reproduce, expected vs. actual behavior, and relevant logs or `quipu doctor` output. Never paste API keys, tokens or real session transcripts.
- **Feature ideas and feedback**: Check existing [issues](https://github.com/evilgaoshu/quipu/issues) and [docs/roadmap.md](docs/roadmap.md) first, then describe the problem you ran into and how you would expect Quipu to behave.
- **Harness compatibility notes**: If you test Quipu with a harness listed in [docs/harness-setup.md](docs/harness-setup.md) (especially untested harnesses or new harness releases), opening an issue with what worked and what broke is directly helpful.
- **Documentation fixes**: Broken links, unclear steps, outdated examples or missing configuration notes can be reported as an issue or fixed directly in a pull request.

## Contributor recognition

Quipu recognizes all forms of contribution, not just merged code. We follow the [all-contributors](https://github.com/all-contributors/all-contributors) specification, tracked in [`.all-contributorsrc`](.all-contributorsrc) and displayed in [`README.md`](README.md#contributors).

Common contribution types we recognize include:

| Type | Key | Examples |
|---|---|---|
| 🐛 Bug reports | `bug` | Filing reproducible bug reports or diagnosing regressions |
| 🤔 Ideas & issues | `ideas` | Feature requests, design feedback, workflow proposals |
| 📖 Documentation | `doc` | README, guides, API docs, examples, typo fixes |
| 📓 User testing | `userTesting` | Testing harnesses, upgrades, or deployments and reporting results |
| ⚠️ Tests | `test` | Unit, integration, contract, or evaluation tests |
| 💻 Code | `code` | Server, CLI, hooks, MCP, or Web UI changes |
| 👀 Reviews | `review` | Reviewing pull requests or design proposals |
| 💬 Questions | `question` | Answering questions or helping triage issues |
| 🛡️ Security | `security` | Responsible vulnerability reports or security hardening |

Contributors are added to `README.md` via the `@all-contributors` bot (commenting `@all-contributors please add @<username> for <types>` on an issue or PR) or via `all-contributors-cli`. Starting with the next release after 1.0.0, each version entry in [CHANGELOG.md](CHANGELOG.md) also lists its contributors by GitHub handle.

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
- `gofmt` and `go vet` must pass; CI runs them together with `go test -race`, a cross-compile matrix, offline evaluations ([docs/evals.md](docs/evals.md)), upgrade tests, the documentation site build and the UI build.
- Database migrations are append-only: never edit a migration that is on `main`; add a new `NNNN_name.sql` in your work stream's number range (see [CLAUDE.md](CLAUDE.md)).
- Public interfaces (REST `/v1`, MCP tools, CLI commands/flags, configuration keys, hooks, data directory) stay backward-compatible within 1.x; see [docs/compatibility.md](docs/compatibility.md). Describe new REST endpoints in [docs/openapi.yaml](docs/openapi.yaml), then run `go test ./internal/contract -update` and commit the updated snapshots in `internal/contract/testdata/`.
- Code comments, identifiers, the README and user documentation are in English. Design documents under `docs/` are in Chinese.
- Never commit secrets, real session transcripts or personal data. Test fixtures use obviously fake keys.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/): `feat(hooks): ...`, `fix(search): ...`, `docs: ...`, `test: ...`, `chore: ...`. Release notes are generated from them, grouped by type, so write the subject for a user reading the changelog.

## Releases

Maintainers cut a release by pushing a `vX.Y.Z` tag on `main`; `.github/workflows/release.yml` runs GoReleaser, which builds the UI, cross-compiles, and publishes archives, `checksums.txt`, SBOMs and a cosign signature to GitHub Releases. Update [CHANGELOG.md](CHANGELOG.md) (including the release's **Contributors** section) in the same change that prepares the release. After the release is published, add the version to `internal/store/testdata/released-versions.txt` and commit its upgrade fixture (`make upgrade-fixture RELEASE=x.y.z`); see [docs/compatibility.md](docs/compatibility.md).

The documentation site is built and link-checked with `make docs` (`site/docsgen`).

## License

By contributing you agree that your contributions are licensed under the [Apache License 2.0](LICENSE).
