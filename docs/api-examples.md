# Quipu REST and MCP API by example

These `curl` sessions walk through the main flows of the v1 API. The contract
(every field, status code and rule) is in [`api.md`](api.md). The examples use
[`jq`](https://jqlang.github.io/jq/) to pick fields out of responses.

```bash
B=http://127.0.0.1:7737      # quipu serve
JAR=$(mktemp)                 # curl cookie jar for the Web session
```

## 1. Set up and sign in

Create the data directory, the admin user and its password, then start the
server:

```bash
printf '%s\n' 'choose-a-long-password' | quipu init --username admin --password-stdin
quipu serve &
# later: quipu user passwd admin   (asks twice on the terminal)
```

Log in. The session token is only in the `quipu_session` cookie (HttpOnly,
SameSite=Lax); the response carries the CSRF token that every cookie-
authenticated write must echo in `X-CSRF-Token`:

```bash
CSRF=$(curl -sS -c "$JAR" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"choose-a-long-password"}' \
  $B/v1/auth/login | jq -r .csrf_token)

# helper: user request with cookie + CSRF token
U() { curl -sS -b "$JAR" -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' "$@"; }

U $B/v1/auth/me | jq '{type: .principal.type, user: .user.username, csrf_token}'
```

A write without the token is refused:

```bash
curl -sS -b "$JAR" -H 'Content-Type: application/json' -d '{"name":"x"}' $B/v1/projects
# {"error":{"code":"csrf_failed","message":"missing or invalid X-CSRF-Token header ..."}}
```

Too many failed logins return `429 rate_limited` with `Retry-After`.

## 2. Projects, settings and bindings

```bash
PID=$(U -d '{
  "name": "quipu",
  "description": "the quipu repository",
  "bindings": [{"type": "git_remote", "pattern": "git@github.com:evilgaoshu/quipu.git"}]
}' $B/v1/projects | jq -r .project.id)

U $B/v1/projects | jq '.items[] | {name: .project.name, perms, can_manage}'

# Policy: PUT replaces the overrides; omitted fields go back to the defaults.
U -X PUT -d '{"inject_budget_tokens": 2000, "extraction": "review", "agent_write_review": false}' \
  $B/v1/projects/$PID/settings
# {"inject_budget_tokens":2000,"prompt_budget_tokens":800,"auto_inject_limit":8,
#  "extraction":"review","agent_write_review":false,"inject_trust":"any"}

U -d '{"type": "path", "pattern": "/home/me/src/quipu"}' $B/v1/projects/$PID/bindings
U $B/v1/projects/$PID/bindings | jq '.items[] | {id, type, pattern}'
U -X DELETE $B/v1/projects/$PID/bindings/<binding_id>

U -X PATCH -d '{"description": "renamed"}' $B/v1/projects/$PID
U -X POST $B/v1/projects/$PID/archive      # read-only from now on
U -X POST $B/v1/projects/$PID/unarchive
```

## 3. Agents, API keys and grants

```bash
AID=$(U -d '{"name": "laptop", "harness": "claude-code"}' $B/v1/agents | jq -r .id)

# The plaintext key is returned exactly once.
KEY=$(U -d '{"name": "default"}' $B/v1/agents/$AID/keys | jq -r .key)

# PUT replaces the agent's whole grant set.
U -X PUT -d "{\"grants\": [{\"project_id\": \"$PID\", \"perms\": [\"read\", \"inject\", \"write\", \"update\"]}]}" \
  $B/v1/agents/$AID/grants | jq '.items[] | {project_id, perms, effective}'

A() { curl -sS -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' "$@"; }
A $B/v1/auth/me | jq .principal

# Agent keys cannot manage agents, keys or grants:
A -d '{}' $B/v1/agents/$AID/keys
# {"error":{"code":"forbidden","message":"this operation requires a user, not an agent"}}

U -X PATCH -d '{"disabled": true}' $B/v1/agents/$AID    # all keys stop working
U -X PATCH -d '{"disabled": false}' $B/v1/agents/$AID
U $B/v1/agents/$AID/keys | jq '.items[] | {id, prefix, last_used_at, revoked_at}'
U -X DELETE $B/v1/agents/$AID/keys/<key_id>              # revoke
```

## 4. Memories: write, edit, history, restore

An agent writes a memory (`trust=agent`):

```bash
MID=$(A -d '{"content": "Builds and tests run on the remote machine de", "kind": "procedure"}' \
  $B/v1/projects/$PID/memories | jq -r .id)
```

The user edits it with optimistic concurrency; a person editing a memory
confirms it (`trust=human`):

```bash
U -X PATCH -d '{"content": "Builds, tests and docker builds run on de", "reason": "be precise", "expected_version": 1}' \
  $B/v1/memories/$MID | jq '{version, trust}'
# {"version":2,"trust":"human"}

U -X PATCH -d '{"content": "x", "expected_version": 1}' $B/v1/memories/$MID
# {"error":{"code":"conflict","message":"memory is at version 2, expected 1"}}

U $B/v1/memories/$MID/versions | jq '.items[] | {version, op, actor: .actor.type, reason}'
U -d '{"version": 1, "reason": "undo"}' $B/v1/memories/$MID/restore | jq '{version, content}'
```

Listing, filtering and paging:

```bash
U "$B/v1/projects/$PID/memories?kind=procedure,decision&trust=human&limit=20" | jq '{n: (.items|length), next_cursor}'
U "$B/v1/projects/$PID/memories?q=docker&status=all"
U "$B/v1/projects/$PID/memories?limit=20&cursor=<next_cursor from the previous page>"
```

Other lifecycle operations:

```bash
U -d '{}' $B/v1/memories/$MID/confirm              # mark an agent memory as human-confirmed
U -d '{"reason": "obsolete"}' $B/v1/memories/$MID/archive
U -d '{"reason": "mistake"}' $B/v1/memories/$MID/delete    # soft delete
U -d '{"version": 0}' $B/v1/memories/$MID/restore           # undo the soft delete
U -X DELETE "$B/v1/memories/$MID?reason=cleanup"            # hard delete: users only
```

## 5. Review queue

An agent cannot silently overwrite a human-confirmed memory. Its change is
queued and the API answers `202 Accepted`:

```bash
A -w '\nHTTP %{http_code}\n' -X PATCH \
  -d '{"content": "Builds run locally now", "reason": "agent thinks so"}' $B/v1/memories/$MID
# {"memory":{... unchanged ...},"review":{"id":"01...","op":"update",...}}
# HTTP 202

U "$B/v1/reviews?status=pending" | jq '.items[] | {id, action, proposer_name, reason, stale,
  current: .current.content, proposed: .proposed.content}'
```

Approve (optionally rewriting the content) or reject:

```bash
U -d '{"note": "partly true", "edited_content": "Builds run on de; quick unit tests may run locally"}' \
  $B/v1/reviews/<review_id>/approve | jq '{status: .review.status, version: .memory.version, trust: .memory.trust}'

U -d '{"note": "not true"}' $B/v1/reviews/<review_id>/reject
```

With `"agent_write_review": true` in the project settings, new agent memories
are also created as `pending` (202) and appear in the queue as `action: "add"`.

## 6. MCP tools with plain JSON-RPC

The MCP endpoint is stateless, so a single POST per call works without
`initialize`:

```bash
M() { curl -sS -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
        -H 'Accept: application/json, text/event-stream' -d "$1" $B/mcp; }

M '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' | jq '[.result.tools[].name]'

# memory_add picks the project from the repository binding.
M '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_add","arguments":{
     "content":"The CI pipeline must stay under 10 minutes","kind":"decision",
     "repo":"https://github.com/evilgaoshu/quipu.git"}}}' \
  | jq '.result.structuredContent | {status, project, id: .memory.id}'
# {"status":"created","project":{"id":"01...","name":"quipu",
#   "reason":"binding git_remote:github.com/evilgaoshu/quipu"},"id":"01..."}

M '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_update","arguments":{
     "id":"<memory id>","content":"The CI pipeline must stay under 10 minutes because reviewers wait on it",
     "reason":"add the why"}}}' | jq .result.structuredContent.status
# "updated"   ("pending_review" if a person had confirmed the memory)

M '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"memory_archive","arguments":{
     "id":"<memory id>","reason":"superseded"}}}' | jq .result.structuredContent.status
# "archived"

# Which project would memory_add use here?
M '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"project_list","arguments":{"cwd":"/home/me/src/quipu"}}}' \
  | jq '.result.structuredContent | {default_write_project, default_write_error}'
```

Tool errors come back as results with `isError: true` and the reason as text,
for example a missing `reason` or an ambiguous project choice that lists the
candidates.

## 7. Sign out

```bash
U -X POST $B/v1/auth/logout          # 204, cookie cleared
curl -sS -b "$JAR" $B/v1/auth/me     # 401 unauthenticated
```
