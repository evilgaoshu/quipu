#!/usr/bin/env bash
# Generate a clean, 100% synthetic seed database for the public Quipu demo
# instance (https://demo.quipumem.com).
#
#   seed.sh <quipu-binary> <out-dir>
#
# Uses ONLY Quipu's public CLI and REST /v1 interfaces (modeled on
# internal/store/testdata/upgrade/seed.sh) so the script stays compatible
# across 1.x releases and never touches SQLite internals directly.
#
# Environment variables (all optional):
#   QUIPU_ADMIN_PASSWORD       Admin password (never logged).
#   QUIPU_ADMIN_PASSWORD_FILE  File whose first line (or QUIPU_ADMIN_PASSWORD=...)
#                              supplies the admin password.
#   DEMO_USERNAME              Public non-admin demo username (default: demo).
#   DEMO_PASSWORD              Public non-admin demo password (default: quipu-demo).
#
# If neither QUIPU_ADMIN_PASSWORD nor QUIPU_ADMIN_PASSWORD_FILE is set, a
# random ephemeral admin password is generated for seeding and discarded.
#
# Requires: bash, curl, jq, openssl (or /dev/urandom).
set -euo pipefail

if [ $# -lt 2 ]; then
  echo "usage: $0 <quipu-binary> <out-dir>" >&2
  exit 2
fi

BIN="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
OUT="$2"
DEMO_USER="${DEMO_USERNAME:-demo}"
DEMO_PASS="${DEMO_PASSWORD:-quipu-demo}"

if [ -n "${QUIPU_ADMIN_PASSWORD:-}" ]; then
  ADMIN_PASS="$QUIPU_ADMIN_PASSWORD"
elif [ -n "${QUIPU_ADMIN_PASSWORD_FILE:-}" ]; then
  if [ ! -r "$QUIPU_ADMIN_PASSWORD_FILE" ]; then
    echo "cannot read QUIPU_ADMIN_PASSWORD_FILE" >&2
    exit 1
  fi
  raw_line="$(head -n 1 "$QUIPU_ADMIN_PASSWORD_FILE" | tr -d '\r\n')"
  if [[ "$raw_line" == QUIPU_ADMIN_PASSWORD=* ]]; then
    ADMIN_PASS="${raw_line#QUIPU_ADMIN_PASSWORD=}"
    ADMIN_PASS="${ADMIN_PASS%\"}"
    ADMIN_PASS="${ADMIN_PASS#\"}"
    ADMIN_PASS="${ADMIN_PASS%\'}"
    ADMIN_PASS="${ADMIN_PASS#\'}"
  else
    ADMIN_PASS="$raw_line"
  fi
else
  ADMIN_PASS="$(openssl rand -base64 24 2>/dev/null || head -c 24 /dev/urandom | base64 | tr -d '\n')"
fi

if [ -z "$ADMIN_PASS" ]; then
  echo "admin password must not be empty" >&2
  exit 1
fi
# quipu init reads QUIPU_ADMIN_PASSWORD_FILE itself (taking the whole line);
# the password is passed explicitly below instead.
unset QUIPU_ADMIN_PASSWORD_FILE QUIPU_ADMIN_PASSWORD

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

WORK="$(mktemp -d)"
H="$WORK/home"
ADMIN_JAR="$WORK/admin.cookies"
DEMO_JAR="$WORK/demo.cookies"
PID=""

cleanup() {
  if [ -n "$PID" ]; then
    kill "$PID" 2>/dev/null || true
    wait "$PID" 2>/dev/null || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

VERSION="$("$BIN" version --json | jq -r .version)"
echo "seeding demo database with quipu $VERSION" >&2

# 1. Initialize a clean data directory with no LLM/embedding provider (FTS5-only)
#    and an admin account whose password is not forced to change.
QUIPU_ADMIN_PASSWORD="$ADMIN_PASS" "$BIN" --home "$H" init \
  --non-interactive --provider none --username admin --temporary-password=false >/dev/null

PORT="$(( 20000 + RANDOM % 20000 ))"
BASE="http://127.0.0.1:$PORT"
# Seed while demo mode is disabled so admin user creation and agent key issuance work.
QUIPU_DEMO_ENABLED=false "$BIN" --home "$H" serve --listen "127.0.0.1:$PORT" --quiet 2>"$WORK/serve.log" &
PID=$!

for _ in $(seq 1 100); do
  curl -fsS "$BASE/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done
curl -fsS "$BASE/healthz" >/dev/null

admin_req() {
  local args=(-sS --fail-with-body -X "$1" -b "$ADMIN_JAR" -c "$ADMIN_JAR" -H "X-CSRF-Token: ${ADMIN_CSRF:-}")
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  curl "${args[@]}" "$BASE$2"
}

demo_req() {
  local args=(-sS --fail-with-body -X "$1" -b "$DEMO_JAR" -c "$DEMO_JAR" -H "X-CSRF-Token: ${DEMO_CSRF:-}")
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  curl "${args[@]}" "$BASE$2"
}

claude_req() {
  local args=(-sS --fail-with-body -X "$1" -H "Authorization: Bearer $CLAUDE_KEY")
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  curl "${args[@]}" "$BASE$2"
}

codex_req() {
  local args=(-sS --fail-with-body -X "$1" -H "Authorization: Bearer $CODEX_KEY")
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  curl "${args[@]}" "$BASE$2"
}

# 2. Admin creates the public non-admin demo user and a synthetic teammate.
ADMIN_LOGIN_BODY="$(jq -nc --arg u "admin" --arg p "$ADMIN_PASS" '{username:$u, password:$p}')"
ADMIN_CSRF="$(admin_req POST /v1/auth/login "$ADMIN_LOGIN_BODY" | jq -r .csrf_token)"

DEMO_USER_BODY="$(jq -nc --arg u "$DEMO_USER" --arg p "$DEMO_PASS" \
  '{username:$u, display_name:"Demo User", email:"demo@aurora-payments.example", is_admin:false, password:$p, must_change_password:false}')"
admin_req POST /v1/users "$DEMO_USER_BODY" >/dev/null

MAYA_BODY='{"username":"maya","display_name":"Maya Lin","email":"maya@aurora-payments.example","is_admin":false}'
admin_req POST /v1/users "$MAYA_BODY" >/dev/null

admin_req POST /v1/auth/logout >/dev/null

# 3. Demo user signs in and creates projects, team, agents, memories, relations,
#    reviews, and synthetic harness sessions.
DEMO_LOGIN_BODY="$(jq -nc --arg u "$DEMO_USER" --arg p "$DEMO_PASS" '{username:$u, password:$p}')"
DEMO_CSRF="$(demo_req POST /v1/auth/login "$DEMO_LOGIN_BODY" | jq -r .csrf_token)"

PERSONAL="$(demo_req GET /v1/projects | jq -r '.items[] | select(.project.kind == "personal") | .project.id' | head -1)"

# Fictional repository project: aurora-payments.
REPO="$(demo_req POST /v1/projects '{
  "name": "aurora-payments",
  "description": "Core payment ledger, settlement pipeline, and webhook gateway for Aurora Payments.",
  "bindings": [
    {"type": "git_remote", "pattern": "https://github.com/aurora-labs/aurora-payments.git"},
    {"type": "path", "pattern": "/workspace/aurora-payments"}
  ]
}' | jq -r .project.id)"

demo_req PUT "/v1/projects/$REPO/settings" '{
  "inject_budget_tokens": 1800,
  "prompt_budget_tokens": 900,
  "auto_inject_limit": 8,
  "extraction": "review",
  "agent_write_review": false,
  "inject_trust": "any",
  "decay": "flag",
  "decay_days": 90
}' >/dev/null

# Team & team project (team projects default to cautious review policies).
TEAM="$(demo_req POST /v1/teams '{
  "name": "aurora-eng",
  "description": "Aurora Engineering — core payments and platform reliability"
}' | jq -r .id)"
demo_req POST "/v1/teams/$TEAM/members" '{"user":"maya","role":"member"}' >/dev/null

TEAMPROJ="$(demo_req POST /v1/projects "$(jq -nc --arg t "$TEAM" '{
  name: "platform-standards",
  kind: "team",
  team_id: $t,
  description: "Cross-service engineering conventions, incident runbooks, and release policies."
}')" | jq -r .project.id)"

# Two agents owned by demo so Sessions, Injections, Agents, and Stats are populated.
CLAUDE_AGENT="$(demo_req POST /v1/agents '{
  "name": "claude-code-aurora",
  "harness": "claude-code",
  "description": "Primary Claude Code assistant for aurora-payments"
}' | jq -r .id)"

CODEX_AGENT="$(demo_req POST /v1/agents '{
  "name": "codex-reviewer",
  "harness": "codex",
  "description": "Codex CLI assistant for PR review and database migrations"
}' | jq -r .id)"

GRANTS_JSON="$(jq -nc --arg p "$PERSONAL" --arg r "$REPO" --arg t "$TEAMPROJ" '{grants:[
  {project_id:$p, perms:["read","inject","write","update","delete"]},
  {project_id:$r, perms:["read","inject","write","update","delete"]},
  {project_id:$t, perms:["read","inject","write"]}
]}')"
demo_req PUT "/v1/agents/$CLAUDE_AGENT/grants" "$GRANTS_JSON" >/dev/null
demo_req PUT "/v1/agents/$CODEX_AGENT/grants" "$GRANTS_JSON" >/dev/null

# Temporary API keys used only during seeding; never printed or stored in output.
CLAUDE_KEY="$(demo_req POST "/v1/agents/$CLAUDE_AGENT/keys" '{"name":"workstation-primary"}' | jq -r .key)"
CODEX_KEY="$(demo_req POST "/v1/agents/$CODEX_AGENT/keys" '{"name":"ci-review-runner"}' | jq -r .key)"

# Helper functions for creating memories.
human_mem() { demo_req POST "/v1/projects/$1/memories" "$2" | jq -r .id; }
claude_mem() { claude_req POST "/v1/projects/$1/memories" "$2" | jq -r .id; }
codex_mem() { codex_req POST "/v1/projects/$1/memories" "$2" | jq -r .id; }

# ---------------------------------------------------------------------------
# 4. Human-confirmed memories (trust=human)
# ---------------------------------------------------------------------------

M_LEDGER="$(human_mem "$REPO" '{
  "content": "Double-entry ledger amounts must always be stored as int64 minor units (cents). Never use floating-point arithmetic for balances or fee calculations.",
  "kind": "decision",
  "mode": "pinned",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/ledger/**"], "tags": ["ledger", "money"]},
  "source": {"harness": "web-ui", "repo": "github.com/aurora-labs/aurora-payments", "branch": "main", "excerpt": "ADR-004: integer minor units"},
  "reason": "core architecture invariant"
}')"

M_TESTS="$(human_mem "$REPO" '{
  "content": "Run ledger invariant tests with TZ=UTC make test-ledger before merging any settlement or balance change.",
  "kind": "procedure",
  "mode": "pinned",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "tags": ["testing", "ci"]},
  "reason": "ci verification step"
}')"

M_LEGACY_IDEMP="$(human_mem "$REPO" '{
  "content": "Webhook deduplication uses Redis SETNX with a 24-hour TTL keyed by provider event ID.",
  "kind": "decision",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/webhook/**"], "tags": ["webhooks", "idempotency"]},
  "reason": "initial webhook dedupe design"
}')"

M_PG_IDEMP="$(human_mem "$REPO" '{
  "content": "Webhook idempotency keys are persisted in PostgreSQL table webhook_events with a unique (provider, event_id) constraint and a 72-hour retention window; Redis SETNX deduplication was retired after a failover drop.",
  "kind": "decision",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/webhook/**"], "tags": ["webhooks", "idempotency", "postgres"]},
  "source": {"harness": "web-ui", "repo": "github.com/aurora-labs/aurora-payments", "branch": "main", "excerpt": "ADR-019: transactional webhook idempotency"},
  "reason": "migrated from Redis to transactional Postgres"
}')"

M_MIGRATIONS="$(human_mem "$REPO" '{
  "content": "Database schema changes on ledger_entries must follow expand-and-contract across two deploys. Never run locking ALTER TABLE ADD COLUMN with a non-constant default.",
  "kind": "procedure",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["migrations/**"], "tags": ["postgres", "migrations"]},
  "reason": "zero-downtime deployment policy"
}')"

M_WEBHOOK_SIG="$(human_mem "$REPO" '{
  "content": "Stripe and Adyen webhook signatures must be verified against the exact raw HTTP request body bytes in internal/webhook/verify.go before JSON unmarshaling.",
  "kind": "fact",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/webhook/**"], "tags": ["security", "webhooks"]},
  "reason": "security requirement"
}')"

M_SETTLEMENT="$(human_mem "$REPO" '{
  "content": "Daily settlement batches cut off at 02:00 UTC and upload reconciled CSVs plus SHA-256 manifests to the settlement bucket.",
  "kind": "fact",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/settlement/**"], "tags": ["settlement", "ops"]},
  "reason": "production schedule"
}')"

M_LOGGING="$(human_mem "$REPO" '{
  "content": "Use structured slog fields payment_id, merchant_id, and idempotency_key on all payment handlers; never log raw PANs, CVVs, or webhook signing secrets.",
  "kind": "preference",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "tags": ["logging", "pci", "security"]},
  "reason": "PCI-DSS logging standard"
}')"

M_HTTP_CLIENT="$(human_mem "$REPO" '{
  "content": "Outbound PSP HTTP clients must enforce a 5s dial timeout, 15s total request timeout, and exponential backoff with full jitter on HTTP 429 and 5xx.",
  "kind": "fact",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/psp/**"], "tags": ["reliability", "http"]},
  "reason": "resilience baseline"
}')"

M_LOADTEST="$(human_mem "$REPO" '{
  "content": "Q3 capacity baseline: 4,200 payment authorizations/sec sustained at p99 38ms across 3 API replicas backed by PgBouncer transaction pooling.",
  "kind": "note",
  "mode": "manual",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "tags": ["performance", "capacity"]},
  "reason": "reference benchmark"
}')"

M_LEGACY_FLAG="$(human_mem "$REPO" '{
  "content": "Temporary feature flag AURORA_LEGACY_RETRY_V1 keeps the pre-outbox webhook retry loop active during rollout.",
  "kind": "note",
  "mode": "manual",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "tags": ["feature-flags"]},
  "reason": "rollout note"
}')"

M_SANDBOX="$(human_mem "$REPO" '{
  "content": "Merchant webhook integration tests target https://sandbox.aurora-payments.example/hooks using the local fixture signing key configured in .env.test.",
  "kind": "fact",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "tags": ["sandbox", "testing"]},
  "reason": "local test environment"
}')"

# Personal project memories.
M_PR_STYLE="$(human_mem "$PERSONAL" '{
  "content": "Keep pull requests focused under 400 lines with Conventional Commit titles and an explicit rollback note.",
  "kind": "preference",
  "mode": "pinned",
  "scope": {"tags": ["git", "code-review"]},
  "reason": "workflow preference"
}')"

M_LINT="$(human_mem "$PERSONAL" '{
  "content": "Run golangci-lint run ./... and go test -race ./internal/ledger/... before requesting PR review.",
  "kind": "procedure",
  "mode": "auto",
  "scope": {"tags": ["go", "ci"]},
  "reason": "pre-PR checklist"
}')"

M_NOTES_STYLE="$(human_mem "$PERSONAL" '{
  "content": "Prefer concise architecture notes with explicit trade-offs and failure modes rather than long narrative summaries.",
  "kind": "preference",
  "mode": "auto",
  "scope": {"tags": ["writing", "docs"]},
  "reason": "communication preference"
}')"

# ---------------------------------------------------------------------------
# 5. Version history: edits (v1 -> v2 -> v3), archive, delete + restore
# ---------------------------------------------------------------------------

demo_req PATCH "/v1/memories/$M_LEDGER" '{
  "content": "Double-entry ledger amounts must always be stored as int64 minor units (cents) with explicit ISO-4217 currency codes. Never use floating-point arithmetic for balances, FX quotes, or fee splits.",
  "reason": "clarify ISO-4217 currency code requirement",
  "expected_version": 1
}' >/dev/null

demo_req PATCH "/v1/memories/$M_LEDGER" '{
  "content": "Double-entry ledger amounts must always be stored as int64 minor units (cents) with explicit ISO-4217 currency codes. Never use floating-point arithmetic; FX conversions round half-even at the settlement boundary.",
  "reason": "document half-even FX rounding rule",
  "expected_version": 2
}' >/dev/null

demo_req PATCH "/v1/memories/$M_MIGRATIONS" '{
  "content": "Database schema changes on ledger_entries must follow expand-and-contract across two deploys. Create new indexes with CREATE INDEX CONCURRENTLY and never hold an AccessExclusive lock during peak traffic.",
  "reason": "add CONCURRENTLY index rule after staging check",
  "expected_version": 1
}' >/dev/null

demo_req PATCH "/v1/memories/$M_PR_STYLE" '{
  "content": "Keep pull requests focused under 400 lines with Conventional Commit titles, tests for edge cases, and an explicit rollback note.",
  "reason": "include edge-case test expectation",
  "expected_version": 1
}' >/dev/null

# Archive retired flag note.
demo_req POST "/v1/memories/$M_LEGACY_FLAG/archive" '{"reason":"AURORA_LEGACY_RETRY_V1 removed after v2 outbox migration completed"}' >/dev/null

# Soft-delete and restore sandbox fact to populate delete + restore version ops.
demo_req POST "/v1/memories/$M_SANDBOX/delete" '{"reason":"accidentally removed during cleanup"}' >/dev/null
demo_req POST "/v1/memories/$M_SANDBOX/restore" '{"version":0,"reason":"still needed for webhook integration suite"}' >/dev/null

# ---------------------------------------------------------------------------
# 6. Agent-extracted / agent-written memories (trust=agent + confirm flow)
# ---------------------------------------------------------------------------

M_AGENT_TZ="$(claude_mem "$REPO" '{
  "content": "internal/settlement/reconcile_test.go depends on TZ=UTC; running on a non-UTC workstation causes midnight cutoff assertions to fail.",
  "kind": "fact",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/settlement/**"], "tags": ["testing", "settlement"]},
  "source": {"harness": "claude-code", "repo": "github.com/aurora-labs/aurora-payments", "branch": "fix/settlement-window", "cwd": "/workspace/aurora-payments", "excerpt": "Setting TZ=UTC fixed TestDailyCutoffBoundary locally"}
}')"

M_AGENT_MOCKS="$(claude_mem "$REPO" '{
  "content": "Regenerate mock PSP gateway responses with go generate ./internal/psp/... after updating fixtures in testdata/psp/.",
  "kind": "procedure",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/psp/**"], "tags": ["psp", "codegen"]},
  "source": {"harness": "claude-code", "repo": "github.com/aurora-labs/aurora-payments", "branch": "feat/adyen-v3", "cwd": "/workspace/aurora-payments", "excerpt": "go generate ./internal/psp/... updates mock_gateway_test.go"}
}')"

M_AGENT_GRPC="$(codex_mem "$REPO" '{
  "content": "The internal gRPC health and metrics probe listens on port 9091, separate from the public HTTP payment gateway on port 8080.",
  "kind": "fact",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["cmd/aurora-api/**"], "tags": ["ops", "grpc"]},
  "source": {"harness": "codex", "repo": "github.com/aurora-labs/aurora-payments", "branch": "main", "cwd": "/workspace/aurora-payments", "excerpt": "healthServer binds :9091 in cmd/aurora-api/main.go"}
}')"

M_AGENT_DLQ="$(codex_mem "$REPO" '{
  "content": "Failed merchant webhook deliveries retry up to 6 times over 8 hours with exponential backoff before moving to the webhook_dlq table.",
  "kind": "note",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/webhook/**"], "tags": ["webhooks", "dlq"]},
  "source": {"harness": "codex", "repo": "github.com/aurora-labs/aurora-payments", "branch": "feat/webhook-dlq", "cwd": "/workspace/aurora-payments", "excerpt": "maxWebhookAttempts = 6, maxBackoffWindow = 8 * time.Hour"}
}')"

M_AGENT_CONFLICT_RETRY="$(codex_mem "$REPO" '{
  "content": "Legacy webhook retry policy documented a 24-hour flat hourly retry loop before alerting operations.",
  "kind": "note",
  "mode": "manual",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/webhook/**"], "tags": ["webhooks"]},
  "source": {"harness": "codex", "repo": "github.com/aurora-labs/aurora-payments", "branch": "main", "cwd": "/workspace/aurora-payments", "excerpt": "Found in archived ops runbook"}
}')"

# Agent writes a memory that the human confirms (trust transitions agent -> human).
M_CONFIRMED="$(claude_mem "$REPO" '{
  "content": "Settlement reconciliation alerts page on-call only when drift exceeds 100 minor units or persists across two consecutive daily runs.",
  "kind": "decision",
  "mode": "auto",
  "scope": {"repos": ["github.com/aurora-labs/aurora-payments"], "paths": ["internal/settlement/**"], "tags": ["alerting", "settlement"]},
  "source": {"harness": "claude-code", "repo": "github.com/aurora-labs/aurora-payments", "branch": "ops/alert-tuning", "cwd": "/workspace/aurora-payments", "excerpt": "Agreed during incident postmortem #412"}
}')"
demo_req POST "/v1/memories/$M_CONFIRMED/confirm" '{"reason":"verified against PagerDuty alerting policy"}' >/dev/null

# Promote PCI logging standard into the shared team project.
M_PROMOTED="$(demo_req POST "/v1/memories/$M_LOGGING/promote" "$(jq -nc --arg t "$TEAMPROJ" '{
  project_id: $t,
  archive_source: false,
  reason: "adopt PCI-safe structured logging across all Aurora services"
}')" | jq -r .memory.id)"

# ---------------------------------------------------------------------------
# 7. Memory-to-memory relations (supersedes, related, contradicts)
# ---------------------------------------------------------------------------

demo_req POST "/v1/memories/$M_PG_IDEMP/relations" "$(jq -nc --arg to "$M_LEGACY_IDEMP" '{
  to_id: $to,
  type: "supersedes",
  note: "Replaced Redis SETNX deduplication with transactional Postgres webhook_events table"
}')" >/dev/null

demo_req POST "/v1/memories/$M_PG_IDEMP/relations" "$(jq -nc --arg to "$M_WEBHOOK_SIG" '{
  to_id: $to,
  type: "related",
  note: "Webhook ingestion verifies raw-body signature before checking idempotency key"
}')" >/dev/null

demo_req POST "/v1/memories/$M_SETTLEMENT/relations" "$(jq -nc --arg to "$M_CONFIRMED" '{
  to_id: $to,
  type: "related",
  note: "Reconciliation alert threshold evaluates output of the 02:00 UTC settlement batch"
}')" >/dev/null

demo_req POST "/v1/memories/$M_MIGRATIONS/relations" "$(jq -nc --arg to "$M_LEDGER" '{
  to_id: $to,
  type: "related",
  note: "Schema migration guardrails protect the double-entry ledger_entries table"
}')" >/dev/null

demo_req POST "/v1/memories/$M_AGENT_DLQ/relations" "$(jq -nc --arg to "$M_AGENT_CONFLICT_RETRY" '{
  to_id: $to,
  type: "contradicts",
  note: "New 8-hour DLQ backoff policy conflicts with legacy 24-hour flat retry runbook"
}')" >/dev/null

# ---------------------------------------------------------------------------
# 8. Reviews: 1 approved, 1 rejected, and 4 pending review queue items
# ---------------------------------------------------------------------------

# Approved review: agent proposes updating a human-confirmed memory.
REV_APPROVED="$(claude_req PATCH "/v1/memories/$M_TESTS" '{
  "content": "Run ledger invariant tests with TZ=UTC make test-ledger and benchmark regressions with make bench-ledger before merging any settlement or balance change.",
  "reason": "include ledger benchmark check added in CI"
}' | jq -r .review.id)"
demo_req POST "/v1/reviews/$REV_APPROVED/approve" '{"note":"good catch, bench-ledger is now required"}' >/dev/null

# Rejected review: agent proposes archiving a human-confirmed memory.
REV_REJECTED="$(codex_req POST "/v1/memories/$M_WEBHOOK_SIG/archive" '{
  "reason": "verification middleware may have moved to API gateway"
}' | jq -r .review.id)"
demo_req POST "/v1/reviews/$REV_REJECTED/reject" '{"note":"still enforced in internal/webhook/verify.go"}' >/dev/null

# Pending review #1: agent proposes adding a new memory to team project platform-standards.
claude_req POST "/v1/projects/$TEAMPROJ/memories" '{
  "content": "All public HTTP services must return an X-Request-Id header and enforce a 30s request body read timeout.",
  "kind": "procedure",
  "mode": "auto",
  "scope": {"tags": ["http", "observability"]},
  "source": {"harness": "claude-code", "repo": "github.com/aurora-labs/aurora-payments", "branch": "main", "excerpt": "Standardized middleware across gateway services"},
  "reason": "proposed team-wide HTTP gateway convention"
}' >/dev/null

# Pending review #2: codex proposes adding a pagination decision to platform-standards.
codex_req POST "/v1/projects/$TEAMPROJ/memories" '{
  "content": "Use opaque keyset cursor pagination instead of SQL OFFSET for all ledger and audit listing endpoints.",
  "kind": "decision",
  "mode": "auto",
  "scope": {"tags": ["api", "postgres"]},
  "source": {"harness": "codex", "repo": "github.com/aurora-labs/aurora-payments", "branch": "feat/cursor-pagination", "excerpt": "OFFSET degraded p99 latency beyond 100k rows"},
  "reason": "prevent deep-pagination table scans"
}' >/dev/null

# Pending review #3: claude proposes updating a human-confirmed memory in aurora-payments.
claude_req PATCH "/v1/memories/$M_HTTP_CLIENT" '{
  "content": "Outbound PSP HTTP clients must enforce a 5s dial timeout, 15s total timeout, exponential backoff with jitter on 429/5xx, and open the circuit breaker after 5 consecutive 5xx responses for 30s.",
  "reason": "document circuit-breaker thresholds added in internal/psp/client.go"
}' >/dev/null

# Pending review #4: codex proposes archiving the Q3 load-test baseline note.
codex_req POST "/v1/memories/$M_LOADTEST/archive" '{
  "reason": "Q3 baseline predates the Q4 PgBouncer upgrade; archive once Q4 numbers land"
}' >/dev/null

# ---------------------------------------------------------------------------
# 9. Synthetic harness sessions & injection logs (with transcript hits for Stats)
# ---------------------------------------------------------------------------

QUIPU_META='{"client":"quipu-hook/demo","repo":"github.com/aurora-labs/aurora-payments","branch":"main","root":"/workspace/aurora-payments"}'

claude_hook() { claude_req POST /v1/hooks/claude-code "$1" >/dev/null; }
codex_hook() { codex_req POST /v1/hooks/codex "$1" >/dev/null; }

# Session 1 (Claude Code): webhook idempotency & signature verification
S1="demo-claude-webhook-01"
claude_hook "$(jq -nc --arg s "$S1" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionStart", source:"startup", quipu:$q}')"
claude_hook "$(jq -nc --arg s "$S1" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"UserPromptSubmit", prompt:"How should we handle duplicate Stripe webhook deliveries and signature verification?", quipu:$q}')"
claude_hook "$(jq -nc --arg s "$S1" --arg m1 "$M_PG_IDEMP" --arg m2 "$M_WEBHOOK_SIG" --arg m3 "$M_LEDGER" --argjson q "$QUIPU_META" \
  '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"Stop", last_assistant_message:("Verified raw-body signature handling per [m:" + $m2 + "] and PostgreSQL webhook_events deduplication per [m:" + $m1 + "], preserving int64 ledger units [m:" + $m3 + "]."), quipu:$q}')"
claude_hook "$(jq -nc --arg s "$S1" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionEnd", reason:"exit", quipu:$q}')"

# Session 2 (Claude Code): settlement batch cutoff & timezone tests
S2="demo-claude-settlement-02"
claude_hook "$(jq -nc --arg s "$S2" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionStart", source:"startup", quipu:$q}')"
claude_hook "$(jq -nc --arg s "$S2" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"UserPromptSubmit", prompt:"Why is reconcile_test.go failing around the 02:00 UTC settlement cutoff?", quipu:$q}')"
claude_hook "$(jq -nc --arg s "$S2" --arg m1 "$M_SETTLEMENT" --arg m2 "$M_AGENT_TZ" --arg m3 "$M_TESTS" --argjson q "$QUIPU_META" \
  '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"Stop", last_assistant_message:("Settlement cutoffs run at 02:00 UTC [m:" + $m1 + "]. Set TZ=UTC as noted in [m:" + $m2 + "] and run the ledger suite [m:" + $m3 + "]."), quipu:$q}')"
claude_hook "$(jq -nc --arg s "$S2" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionEnd", reason:"exit", quipu:$q}')"

# Session 3 (Codex): zero-downtime migration review
S3="demo-codex-migration-03"
codex_hook "$(jq -nc --arg s "$S3" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionStart", source:"startup", quipu:$q}')"
codex_hook "$(jq -nc --arg s "$S3" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"UserPromptSubmit", prompt:"Review this Postgres migration adding a new column and index on ledger_entries", quipu:$q}')"
codex_hook "$(jq -nc --arg s "$S3" --arg m1 "$M_MIGRATIONS" --arg m2 "$M_LEDGER" --argjson q "$QUIPU_META" \
  '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"Stop", last_assistant_message:("Flagged locking ALTER TABLE per [m:" + $m1 + "] and confirmed int64 minor units remain intact per [m:" + $m2 + "]."), quipu:$q}')"
codex_hook "$(jq -nc --arg s "$S3" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionEnd", reason:"exit", quipu:$q}')"

# Session 4 (Codex): outbound PSP client timeouts & PCI logging
S4="demo-codex-psp-04"
codex_hook "$(jq -nc --arg s "$S4" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionStart", source:"startup", quipu:$q}')"
codex_hook "$(jq -nc --arg s "$S4" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"UserPromptSubmit", prompt:"Check PSP HTTP timeout settings and slog structured logging fields for PCI compliance", quipu:$q}')"
codex_hook "$(jq -nc --arg s "$S4" --arg m1 "$M_HTTP_CLIENT" --arg m2 "$M_LOGGING" --argjson q "$QUIPU_META" \
  '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"Stop", last_assistant_message:("Verified 5s dial / 15s total timeouts [m:" + $m1 + "] and structured slog fields without PAN/CVV leakage [m:" + $m2 + "]."), quipu:$q}')"
codex_hook "$(jq -nc --arg s "$S4" --argjson q "$QUIPU_META" '{session_id:$s, cwd:"/workspace/aurora-payments", hook_event_name:"SessionEnd", reason:"exit", quipu:$q}')"

# Wait briefly for background extraction jobs (skipped cleanly with no LLM provider).
LAST_SESSION="$(demo_req GET /v1/sessions | jq -r '.items[0].id')"
for _ in $(seq 1 100); do
  [ "$(demo_req GET "/v1/sessions/$LAST_SESSION" | jq '.extraction_runs | length')" -gt 0 ] && break
  sleep 0.1
done
sleep 0.5

# Exercise FTS5 keyword search so use_count and search behavior are verified.
demo_req POST /v1/search '{"query":"webhook idempotency postgres","limit":10}' >/dev/null
demo_req POST /v1/search '{"query":"ledger minor units settlement","limit":10}' >/dev/null

# Sanity-check populated counts before snapshotting.
OVERVIEW="$(demo_req GET /v1/stats/overview)"
INJ_STATS="$(demo_req GET /v1/stats/injections)"
MEM_TOTAL="$(jq -r '.memories.total' <<<"$OVERVIEW")"
PENDING_REVIEWS="$(jq -r '.pending_reviews' <<<"$OVERVIEW")"
INJ_COUNT="$(jq -r '.injections' <<<"$INJ_STATS")"
HIT_ITEMS="$(jq -r '.hit_items' <<<"$INJ_STATS")"

echo "seed summary: memories=$MEM_TOTAL pending_reviews=$PENDING_REVIEWS injections=$INJ_COUNT hit_items=$HIT_ITEMS" >&2
if [ "$MEM_TOTAL" -lt 15 ] || [ "$PENDING_REVIEWS" -lt 3 ] || [ "$INJ_COUNT" -lt 4 ]; then
  echo "unexpectedly low seed counts" >&2
  exit 1
fi

demo_req POST /v1/auth/logout >/dev/null

# 10. Gracefully stop server and snapshot clean checkpointed SQLite DB.
kill -TERM "$PID"
wait "$PID" || true
PID=""

if [ -s "$H/quipu.db-wal" ]; then
  echo "write-ahead log not checkpointed at shutdown" >&2
  exit 1
fi

cp "$H/quipu.db" "$OUT/quipu.db"
chmod 0600 "$OUT/quipu.db"

echo "wrote $OUT/quipu.db ($(wc -c <"$OUT/quipu.db") bytes)" >&2
