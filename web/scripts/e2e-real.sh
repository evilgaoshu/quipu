#!/usr/bin/env bash
# Runs the Playwright specs against a real `quipu serve` (e2e/real*.spec.ts).
#
# Builds the UI and the binary, initialises a throwaway data directory, starts
# the server on 127.0.0.1:${QUIPU_E2E_PORT:-7799} and runs the specs. Model
# credentials come only from the environment or ~/.config/quipu/dev.env
# (QUIPU_TEST_BASE_URL, QUIPU_TEST_API_KEY, QUIPU_TEST_EMBED_MODEL,
# QUIPU_TEST_LLM_MODEL); without them the server runs keyword-only and the
# prompt-injection checks are skipped. Nothing secret is printed or written
# to the data directory's config file.
#
#   web/scripts/e2e-real.sh            # from the repository root
#   SKIP_BUILD=1 web/scripts/e2e-real.sh
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
export PATH="/usr/local/go/bin:$PATH"
port="${QUIPU_E2E_PORT:-7799}"
work="$(mktemp -d)"
bin="$work/quipu"

if [ -f "$HOME/.config/quipu/dev.env" ]; then
  set -a
  # shellcheck disable=SC1091
  . "$HOME/.config/quipu/dev.env"
  set +a
fi

if [ -z "${SKIP_BUILD:-}" ]; then
  (cd web && npm run build >/dev/null)
  find internal/webui/dist -mindepth 1 ! -name .keep -delete
  cp -R web/dist/. internal/webui/dist/
fi
CGO_ENABLED=0 go build -o "$bin" ./cmd/quipu

export QUIPU_HOME="$work/home"
password="e2e-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
printf '%s\n' "$password" | "$bin" init --non-interactive --username admin --password-stdin --temporary-password=false >/dev/null

env_args=()
if [ -n "${QUIPU_TEST_BASE_URL:-}" ] && [ -n "${QUIPU_TEST_API_KEY:-}" ]; then
  env_args+=(
    QUIPU_EMBEDDING_PROVIDER=gemini
    QUIPU_EMBEDDING_BASE_URL="$QUIPU_TEST_BASE_URL"
    QUIPU_EMBEDDING_API_KEY="$QUIPU_TEST_API_KEY"
    QUIPU_EMBEDDING_MODEL="${QUIPU_TEST_EMBED_MODEL:-gemini-embedding-2}"
    QUIPU_EMBEDDING_DIM=768
    QUIPU_LLM_PROVIDER=gemini
    QUIPU_LLM_BASE_URL="$QUIPU_TEST_BASE_URL"
    QUIPU_LLM_API_KEY="$QUIPU_TEST_API_KEY"
    QUIPU_LLM_MODEL="${QUIPU_TEST_LLM_MODEL:-gemini-4-hydrogen}"
    QUIPU_LLM_MAX_TOKENS=8192
  )
  export QUIPU_E2E_EMBEDDING=1
fi

env "${env_args[@]}" "$bin" serve --listen "127.0.0.1:$port" >"$work/serve.log" 2>&1 &
server=$!
trap 'kill $server 2>/dev/null || true; wait $server 2>/dev/null || true; cp "$work/serve.log" "$root/web/test-results/serve.log" 2>/dev/null || true; rm -rf "$work"' EXIT

for _ in $(seq 1 50); do
  curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && break
  sleep 0.2
done

mkdir -p web/test-results
cd web
QUIPU_E2E_URL="http://127.0.0.1:$port" QUIPU_E2E_PASSWORD="$password" \
  npx playwright test --workers=1 e2e/real "$@"
