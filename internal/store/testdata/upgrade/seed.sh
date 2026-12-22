#!/usr/bin/env bash
# Build an upgrade-test fixture with a released quipu binary.
#
#   seed.sh <quipu-binary> <out-dir>
#
# Initialises a fresh data directory with the given binary, starts it, and
# fills the database through the public interfaces (CLI and REST /v1 only,
# so the same script works for every 1.x release): users, a team with a
# member, an invitation and a team project, a repository project with a
# binding and settings, an agent with a key and grants, memories with several
# versions (edits, archive, soft delete, restore, confirm, promotion), reviews
# (approved, rejected, pending) and a harness session with injections.
#
# Writes <out-dir>/quipu.db and <out-dir>/manifest.json. The manifest holds
# the ids, the test credentials and "snapshots": GET responses recorded with
# the old binary. internal/store/upgrade_test.go migrates a copy of the
# database with the current code and checks that every snapshot field is
# still returned with the same value (fields may be added, never changed or
# removed), then reads and writes through the API.
#
# The password and API key below only unlock this throwaway fixture.
# Requires bash, curl and jq.
set -euo pipefail

BIN="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
OUT="$2"
PASSWORD="upgrade-test-password"
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

WORK="$(mktemp -d)"
H="$WORK/home"
JAR="$WORK/cookies"
SNAPS="$WORK/snaps.jsonl"
: >"$SNAPS"
PID=""
cleanup() {
  if [ -n "$PID" ]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi
  rm -rf "$WORK"
}
trap cleanup EXIT

VERSION="$("$BIN" version --json | jq -r .version)"
echo "seeding with quipu $VERSION" >&2

# Since 1.0.1 a password set by init or by an administrator is temporary by
# default: the session gets 403 until it is changed. Both users keep the
# password above, so opt out (earlier releases ignore the variable).
QUIPU_ADMIN_PASSWORD="$PASSWORD" QUIPU_ADMIN_PASSWORD_TEMPORARY=false \
  "$BIN" --home "$H" init --non-interactive --provider none --username alice >/dev/null
# Earlier releases reject unknown request fields, so send the opt-out for bob
# only to a binary that has the feature.
PERMANENT=""
if [[ "$("$BIN" init --help)" == *--temporary-password* ]]; then PERMANENT=',"must_change_password":false'; fi
"$BIN" --home "$H" agent create upgrade-agent --harness claude-code \
  --description "upgrade test agent" --perms read,inject,write,update,delete --json >"$WORK/agent.json"
KEY="$(jq -r .api_key "$WORK/agent.json")"
AGENT_ID="$(jq -r .agent.id "$WORK/agent.json")"

PORT="$(( 20000 + RANDOM % 20000 ))"
BASE="http://127.0.0.1:$PORT"
"$BIN" --home "$H" serve --listen "127.0.0.1:$PORT" --quiet 2>"$WORK/serve.log" &
PID=$!
for _ in $(seq 1 100); do
  curl -fsS "$BASE/healthz" >/dev/null 2>&1 && break
  sleep 0.1
done
curl -fsS "$BASE/healthz" >/dev/null

# user <method> <path> [json]: as alice with the session cookie and CSRF token.
user() {
  local args=(-sS --fail-with-body -X "$1" -b "$JAR" -c "$JAR" -H "X-CSRF-Token: ${CSRF:-}")
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  curl "${args[@]}" "$BASE$2"
}
# agent <method> <path> [json]: with the agent's API key.
agent() {
  local args=(-sS --fail-with-body -X "$1" -H "Authorization: Bearer $KEY")
  if [ $# -ge 3 ]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  curl "${args[@]}" "$BASE$2"
}
snap() { user GET "$1" | jq -c --arg p "$1" '{path: $p, body: .}' >>"$SNAPS"; }

CSRF="$(user POST /v1/auth/login "{\"username\":\"alice\",\"password\":\"$PASSWORD\"}" | jq -r .csrf_token)"
ALICE_ID="$(user GET /v1/auth/me | jq -r .user.id)"
PERSONAL="$(user GET /v1/projects | jq -r '.items[] | select(.project.kind == "personal") | .project.id' | head -1)"

# A repository project with a binding and non-default settings.
REPO="$(user POST /v1/projects '{"name":"upgrade-repo","description":"bound to a repository",
  "bindings":[{"type":"git_remote","pattern":"https://github.com/example/upgrade.git"},{"type":"path","pattern":"/srv/upgrade"}]}' | jq -r .project.id)"
user PUT "/v1/projects/$REPO/settings" '{"inject_budget_tokens":2000,"extraction":"review","inject_trust":"human"}' >/dev/null

# A second user, a team with both, an open invitation and a team project.
BOB="$(user POST /v1/users "{\"username\":\"bob\",\"display_name\":\"Bob\",\"email\":\"bob@example.com\",\"password\":\"$PASSWORD\"$PERMANENT}" | jq -r .id)"
TEAM="$(user POST /v1/teams '{"name":"core","description":"upgrade test team"}' | jq -r .id)"
user POST "/v1/teams/$TEAM/members" '{"user":"bob","role":"member"}' >/dev/null
user POST "/v1/teams/$TEAM/invites" '{"role":"viewer","expires_in_hours":720,"note":"for carol"}' >/dev/null
TEAMPROJ="$(user POST /v1/projects "{\"name\":\"core-notes\",\"kind\":\"team\",\"team_id\":\"$TEAM\"}" | jq -r .project.id)"

user PUT "/v1/agents/$AGENT_ID/grants" "{\"grants\":[
  {\"project_id\":\"$PERSONAL\",\"perms\":[\"read\",\"inject\",\"write\",\"update\",\"delete\"]},
  {\"project_id\":\"$REPO\",\"perms\":[\"read\",\"inject\",\"write\",\"update\"]},
  {\"project_id\":\"$TEAMPROJ\",\"perms\":[\"read\",\"inject\",\"write\"]}]}" >/dev/null
user POST "/v1/agents/$AGENT_ID/keys" '{"name":"spare"}' >/dev/null

# Memories written by the user (trust=human).
mem() { user POST "/v1/projects/$1/memories" "$2" | jq -r .id; }
M1="$(mem "$PERSONAL" '{"content":"Builds and tests run on the remote build machine, never locally.","kind":"procedure","mode":"pinned","reason":"seed"}')"
M2="$(mem "$PERSONAL" '{"content":"The user prefers small commits with Conventional Commit messages.","kind":"preference","scope":{"tags":["git"]}}')"
M3="$(mem "$REPO" '{"content":"We chose SQLite with WAL over Postgres to keep a single binary.","kind":"decision","scope":{"repos":["github.com/example/upgrade"],"paths":["internal/store/**"]},
  "source":{"harness":"curl","repo":"github.com/example/upgrade","branch":"main","excerpt":"decided in review"}}')"
M4="$(mem "$REPO" '{"content":"Temporary note about a flaky test in the importer.","kind":"note","mode":"manual"}')"
M5="$(mem "$PERSONAL" '{"content":"Old fact that will be deleted and restored.","kind":"fact"}')"

# Versions: edit, archive and unarchive, soft delete and restore.
user PATCH "/v1/memories/$M2" '{"content":"The user prefers small, focused commits with Conventional Commit messages.","reason":"clarify","expected_version":1}' >/dev/null
user POST "/v1/memories/$M4/archive" '{"reason":"fixed"}' >/dev/null
user POST "/v1/memories/$M5/delete" '{"reason":"oops"}' >/dev/null
user POST "/v1/memories/$M5/restore" '{"version":0,"reason":"undo"}' >/dev/null

# Agent writes: its own memory (trust=agent), then a confirm by the user.
M6="$(agent POST "/v1/projects/$PERSONAL/memories" '{"content":"The importer test needs TZ=UTC.","kind":"fact","source":{"harness":"claude-code","repo":"github.com/example/upgrade","branch":"main","excerpt":"TZ=UTC fixed it"}}' | jq -r .id)"
M7="$(agent POST "/v1/projects/$PERSONAL/memories" '{"content":"Run go vet before pushing.","kind":"procedure"}' | jq -r .id)"
user POST "/v1/memories/$M7/confirm" '{"reason":"looks right"}' >/dev/null

# Reviews: agent changes to human memories, and an agent write to the team project.
R1="$(agent PATCH "/v1/memories/$M1" '{"content":"Builds, tests and benchmarks run on the remote build machine.","reason":"benchmarks too"}' | jq -r .review.id)"
R2="$(agent POST "/v1/memories/$M3/archive" '{"reason":"outdated?"}' | jq -r .review.id)"
R3JSON="$(agent POST "/v1/projects/$TEAMPROJ/memories" '{"content":"Release notes are written in CHANGELOG.md.","kind":"procedure"}')"
R3="$(jq -r .review.id <<<"$R3JSON")"
M8="$(jq -r .memory.id <<<"$R3JSON")"
user POST "/v1/reviews/$R1/approve" '{"note":"ok"}' >/dev/null
user POST "/v1/reviews/$R2/reject" '{"note":"still valid"}' >/dev/null

# Promotion of a personal memory into the team project.
M9="$(user POST "/v1/memories/$M2/promote" "{\"project_id\":\"$TEAMPROJ\",\"reason\":\"team convention\"}" | jq -r .memory.id)"

# A harness session through the hook endpoint (as Claude Code's http hook).
SID="upgrade-session-1"
hook() { agent POST /v1/hooks/claude-code "$1" >/dev/null; }
hook "{\"session_id\":\"$SID\",\"cwd\":\"/srv/upgrade\",\"hook_event_name\":\"SessionStart\",\"source\":\"startup\"}"
hook "{\"session_id\":\"$SID\",\"cwd\":\"/srv/upgrade\",\"hook_event_name\":\"UserPromptSubmit\",\"prompt\":\"where do builds run?\"}"
hook "{\"session_id\":\"$SID\",\"cwd\":\"/srv/upgrade\",\"hook_event_name\":\"Stop\",\"last_assistant_message\":\"Builds run on the remote machine.\"}"
hook "{\"session_id\":\"$SID\",\"cwd\":\"/srv/upgrade\",\"hook_event_name\":\"SessionEnd\",\"reason\":\"exit\"}"
SESSION="$(user GET /v1/sessions | jq -r '.items[0].id')"
# Let the background worker finish the session-end extraction (without a
# model it records a skipped run) so the snapshots do not race with it.
for _ in $(seq 1 100); do
  [ "$(user GET "/v1/sessions/$SESSION" | jq '.extraction_runs | length')" -gt 0 ] && break
  sleep 0.1
done
sleep 0.5

# Snapshots of what the old binary returns.
for m in "$M1" "$M2" "$M3" "$M4" "$M5" "$M6" "$M7" "$M8" "$M9"; do
  snap "/v1/memories/$m"
  snap "/v1/memories/$m/versions"
done
snap "/v1/projects/$PERSONAL/memories?status=all"
snap "/v1/projects"
snap "/v1/projects/$REPO"
snap "/v1/projects/$REPO/settings"
snap "/v1/projects/$REPO/bindings"
snap "/v1/reviews?status=all"
snap "/v1/reviews/$R1"
snap "/v1/agents"
snap "/v1/agents/$AGENT_ID/keys"
snap "/v1/agents/$AGENT_ID/grants"
snap "/v1/users"
snap "/v1/teams"
snap "/v1/teams/$TEAM/members"
snap "/v1/teams/$TEAM/invites"
snap "/v1/sessions/$SESSION"
snap "/v1/injections"
snap "/v1/audit?limit=200"

user POST /v1/auth/logout >/dev/null
kill -TERM "$PID"
wait "$PID" || true
PID=""

if [ -s "$H/quipu.db-wal" ]; then
  echo "write-ahead log not checkpointed at shutdown" >&2
  exit 1
fi
cp "$H/quipu.db" "$OUT/quipu.db"
chmod 0644 "$OUT/quipu.db"

jq -n --arg version "$VERSION" --arg password "$PASSWORD" --arg key "$KEY" \
  --arg alice "$ALICE_ID" --arg bob "$BOB" --arg agent "$AGENT_ID" \
  --arg personal "$PERSONAL" --arg repo "$REPO" --arg team "$TEAM" --arg team_project "$TEAMPROJ" \
  --arg session "$SESSION" --arg session_external "$SID" \
  --arg m1 "$M1" --arg m2 "$M2" --arg m3 "$M3" --arg m4 "$M4" --arg m5 "$M5" \
  --arg m6 "$M6" --arg m7 "$M7" --arg m8 "$M8" --arg m9 "$M9" \
  --arg r1 "$R1" --arg r2 "$R2" --arg r3 "$R3" \
  --slurpfile snaps "$SNAPS" \
  '{version: $version, username: "alice", password: $password, agent_key: $key,
    ids: {alice: $alice, bob: $bob, agent: $agent, personal_project: $personal, repo_project: $repo,
          team: $team, team_project: $team_project, session: $session, session_external_id: $session_external,
          pinned_memory: $m1, edited_memory: $m2, repo_memory: $m3, archived_memory: $m4, restored_memory: $m5,
          agent_memory: $m6, confirmed_memory: $m7, pending_memory: $m8, promoted_memory: $m9,
          approved_review: $r1, rejected_review: $r2, pending_review: $r3},
    snapshots: $snaps}' >"$OUT/manifest.json"

echo "wrote $OUT/quipu.db ($(wc -c <"$OUT/quipu.db") bytes) and manifest.json" >&2
