#!/usr/bin/env bash
# Deploy the quipumem.com static site.
#
#   site/deploy.sh            sync site/public to the server
#   site/deploy.sh --nginx    also install site/nginx/quipumem.com.conf
#                             (nginx -t before reload; rolls back on failure)
#
# Requires an SSH alias or host with root access (default "de").
# No secrets live here: authentication is your SSH key.
#
# Environment overrides:
#   QUIPU_SITE_HOST   ssh destination           (default: de)
#   QUIPU_SITE_ROOT   remote document root      (default: /www/wwwroot/quipumem.com)
#   QUIPU_NGINX_BIN   nginx binary on the host  (default: /www/server/nginx/sbin/nginx)
#   QUIPU_NGINX_CONF  vhost config destination  (default: /www/server/panel/vhost/nginx/quipumem.com.conf)
set -euo pipefail

HOST="${QUIPU_SITE_HOST:-de}"
ROOT="${QUIPU_SITE_ROOT:-/www/wwwroot/quipumem.com}"
NGINX="${QUIPU_NGINX_BIN:-/www/server/nginx/sbin/nginx}"
CONF="${QUIPU_NGINX_CONF:-/www/server/panel/vhost/nginx/quipumem.com.conf}"

SITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WITH_NGINX=0
for arg in "$@"; do
  case "$arg" in
    --nginx) WITH_NGINX=1 ;;
    -h|--help) sed -n '2,16p' "$0"; exit 0 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

# Cache-busting token for asset URLs (?v=dev -> ?v=<sha>).
VERSION="$(git -C "$SITE_DIR" describe --always --dirty 2>/dev/null || date +%Y%m%d%H%M%S)"

STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
cp -R "$SITE_DIR/public/." "$STAGE/"
find "$STAGE" -name '*.html' -exec sed -i.bak "s/?v=dev/?v=${VERSION}/g" {} +
find "$STAGE" -name '*.bak' -delete

echo "==> syncing site ($VERSION) to $HOST:$ROOT"
ssh "$HOST" "mkdir -p '$ROOT'"
# Keep the ACME webroot challenge directory when deleting stale files.
rsync -rlz --delete --chmod=D755,F644 --exclude '/.well-known/' "$STAGE/" "$HOST:$ROOT/"
ssh "$HOST" "chown -R www:www '$ROOT' 2>/dev/null || true"

if [ "$WITH_NGINX" = 1 ]; then
  echo "==> installing nginx config to $HOST:$CONF"
  scp -q "$SITE_DIR/nginx/quipumem.com.conf" "$HOST:$CONF.new"
  ssh "$HOST" bash -s -- "$CONF" "$NGINX" <<'REMOTE'
set -euo pipefail
conf="$1"; nginx="$2"
mkdir -p "$(dirname "$conf")/extension/quipumem.com" "$(dirname "$conf")/well-known"
touch "$(dirname "$conf")/well-known/quipumem.com.conf"
backup=""
if [ -f "$conf" ]; then
  mkdir -p /root/backup/nginx
  backup="/root/backup/nginx/$(basename "$conf").$(date +%Y%m%d%H%M%S)"
  cp -p "$conf" "$backup"
fi
mv "$conf.new" "$conf"
if "$nginx" -t; then
  "$nginx" -s reload
  echo "nginx reloaded"
else
  echo "nginx -t failed, rolling back" >&2
  if [ -n "$backup" ]; then mv "$backup" "$conf"; else rm -f "$conf"; fi
  "$nginx" -t
  exit 1
fi
REMOTE
fi

echo "==> checking https://quipumem.com/"
curl -fsS -o /dev/null -w '%{http_code} %{url_effective}\n' https://quipumem.com/ || echo "warning: site check failed" >&2
