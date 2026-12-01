# Security policy

Quipu stores what coding agents learn about your code, and it hands that text back to agents. Bugs that let someone read, inject or alter memories they should not, or that leak secrets, are security issues and we treat them as such.

## Reporting a vulnerability

Please report vulnerabilities **privately** through GitHub's private vulnerability reporting:

1. Go to <https://github.com/evilgaoshu/quipu/security/advisories/new> (repository **Security** tab → **Report a vulnerability**).
2. Describe the issue, the affected version (`quipu version`), and steps to reproduce. A proof of concept helps but is not required.

Do not open a public issue or pull request for a vulnerability, and do not include real credentials or private data in the report.

We aim to acknowledge a report within 3 working days and to agree on a fix and disclosure timeline with you, normally within 90 days. We credit reporters in the advisory unless you prefer otherwise.

## Supported versions

Security fixes go into the latest 1.x minor release (currently 1.0.x). Upgrades within 1.x are backward compatible ([compatibility](docs/compatibility.md)), so please upgrade before reporting if you can.

## Scope

In scope, for example:

- an agent or user reading, searching or receiving injected memories without the required permission (`read`, `inject`) on the project;
- writing, changing or deleting memories, grants, users or settings without permission, or bypassing the review queue and trust rules;
- authentication or session flaws (API keys, Web sessions, CSRF);
- secrets surviving redaction in a way the documentation says they should not, or provider API keys leaking through the API, logs or exports;
- vulnerabilities in `install.sh`, the release artifacts or their verification.

Out of scope:

- running the server on a public address without TLS or a reverse proxy, contrary to the documentation;
- attacks that require control of the user's account, machine or Quipu data directory;
- prompt injection by content that a user with write permission deliberately stores (memories are marked as reference data, but models may still follow them; report concrete bypasses of the trust rules instead);
- secret patterns the scanner does not know: please open a regular issue with a fake example.

## Verifying releases

Release archives are listed with their SHA-256 in `checksums.txt`, which is signed with Sigstore keyless signing by the release workflow:

```sh
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/evilgaoshu/quipu/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
sha256sum --ignore-missing -c checksums.txt
```

`install.sh` checks the SHA-256 always and the signature when `cosign` is installed.
