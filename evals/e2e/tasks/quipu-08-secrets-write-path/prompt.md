# Task: Scan and Redact Secrets Across Every Memory Write Path

## Background
Memories extracted from sessions or created via REST/MCP can accidentally contain API keys, JWTs, PEM keys, URL credentials, or passwords. Quipu must never persist raw secrets in the database.

## Requirements
1. Implement `internal/secrets` with detection and redaction rules covering major provider keys (OpenAI, Anthropic, GitHub, AWS, Google, Slack, Stripe, Quipu), JWTs, PEM private keys, URL credentials, bearer tokens, password/token assignments, and a conservative high-entropy fallback, replacing values with `[REDACTED:<type>]` markers and returning the list of redacted types.
2. Enforce redaction centrally in the service layer on **every** memory write path (memory create, memory update, review edit, and extraction proposal)—not just in one API handler.
3. Expose the redaction types on the domain memory model (`redactions`) and surface them consistently in both REST and MCP responses.
4. Add unit tests covering secret patterns, non-secret false positives, and write-path redaction.
