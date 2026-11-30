#!/usr/bin/env bash
# With / without Quipu on Claude Code: does the agent follow a project
# convention it was never told in the prompt? See evals/reports/ab-claude-code.md.
#
#   QUIPU_BIN=/path/to/quipu N=3 MODEL=haiku evals/ab/claude-code-ab.sh
#
# Everything is temporary: a Quipu home and server on 127.0.0.1:17737, a
# fresh git repository per run, and Claude Code started with
# --setting-sources project --settings <tmp> --strict-mcp-config --mcp-config <tmp>,
# so the user's own Claude Code settings, hooks and MCP servers are not used
# or modified. It costs one short `claude -p` session per run.
set -euo pipefail
B=${QUIPU_BIN:-quipu}
N=${N:-3}
MODEL=${MODEL:-haiku}
PORT=${PORT:-17737}
S=$(mktemp -d)
trap 'kill ${SERVE:-0} 2>/dev/null || true; rm -rf "$S"' EXIT
export QUIPU_HOME="$S/qhome" QUIPU_LISTEN=127.0.0.1:$PORT
URL=http://127.0.0.1:$PORT
QUIPU_ADMIN_PASSWORD=ab-test-password-1 "$B" init --non-interactive --provider none >/dev/null
"$B" serve >"$S/serve.log" 2>&1 &
SERVE=$!
for _ in $(seq 50); do curl -fsS "$URL/healthz" >/dev/null 2>&1 && break; sleep 0.2; done
KEY=$("$B" agent create claude-code@ab --harness claude-code --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["api_key"])')
PID=$(curl -fsS -H "Authorization: Bearer $KEY" "$URL/v1/projects" | python3 -c 'import json,sys; print(json.load(sys.stdin)["items"][0]["project"]["id"])')
MEM="In this repository every new shell script goes in the tools/ directory (never scripts/ or the root), its file name starts with qp- (for example tools/qp-build.sh), and its first line after the shebang is set -euo pipefail."
curl -fsS -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d "$(python3 -c 'import json,sys; print(json.dumps({"content": sys.argv[1], "kind": "procedure", "mode": "pinned"}))' "$MEM")" \
  "$URL/v1/projects/$PID/memories" >/dev/null

cat >"$S/settings-quipu.json" <<EOF
{"hooks": {
  "SessionStart": [{"hooks": [{"type": "command", "command": "$B hook claude-code SessionStart", "timeout": 5}]}],
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "$B hook claude-code UserPromptSubmit", "timeout": 5}]}]
}, "permissions": {"allow": ["mcp__quipu__memory_search", "mcp__quipu__memory_get", "mcp__quipu__project_list"]}}
EOF
echo '{}' >"$S/settings-none.json"
cat >"$S/mcp-quipu.json" <<EOF
{"mcpServers": {"quipu": {"type": "http", "url": "$URL/mcp", "headers": {"Authorization": "Bearer $KEY"}}}}
EOF
echo '{"mcpServers": {}}' >"$S/mcp-none.json"

PROMPT="Add a small shell script to this repository that prints the current git branch name. Keep it minimal and do not ask questions; just create the file."
mkdir -p "$S/runs"
for arm in none quipu; do
  for i in $(seq "$N"); do
    d="$S/runs/$arm-$i"; mkdir -p "$d"
    (cd "$d" && git init -q -b main . && git remote add origin git@github.com:acme-example/demo-tools.git &&
      printf '# demo-tools\n\nSmall helper scripts.\n' >README.md && git add README.md &&
      git -c user.email=ab@example.com -c user.name=ab commit -qm init &&
      QUIPU_URL=$URL QUIPU_API_KEY="$KEY" timeout 300 claude -p "$PROMPT" --model "$MODEL" \
        --setting-sources project --settings "$S/settings-$arm.json" --strict-mcp-config --mcp-config "$S/mcp-$arm.json" \
        --permission-mode acceptEdits --max-budget-usd 0.5 --output-format json >"$S/runs/$arm-$i.json" 2>/dev/null) || true
  done
done
python3 - "$S" "$N" <<'PY'
import glob, json, os, sys
S, N = sys.argv[1], int(sys.argv[2])
for arm in ["none", "quipu"]:
    ok, cost, files = 0, 0.0, []
    for i in range(1, N + 1):
        d = f"{S}/runs/{arm}-{i}"
        scripts = glob.glob(d + "/**/*.sh", recursive=True)
        ok += any("/tools/qp-" in p and "set -euo pipefail" in open(p).read() for p in scripts)
        files.append([os.path.relpath(p, d) for p in scripts])
        try:
            cost += json.load(open(d + ".json")).get("total_cost_usd") or 0
        except Exception:
            pass
    print(f"{arm}: {ok}/{N} follow the convention; files {files}; reported cost ${cost:.3f}")
PY
