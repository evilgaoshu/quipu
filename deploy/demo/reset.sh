#!/usr/bin/env bash
# Reset the public Quipu demo database back to its clean seed snapshot.
# Invoked hourly by quipu-demo-reset.service / quipu-demo-reset.timer.
#
# The snapshot's timestamps are frozen at seed time, so the Stats page's
# 30-day window would eventually go empty. When the snapshot is older than
# DEMO_RESEED_HOURS, it is regenerated first with seed.sh (on a private
# loopback port while the live demo keeps serving); if that fails, the
# existing snapshot is used.
set -euo pipefail

SERVICE="${DEMO_SERVICE:-quipu-demo.service}"
DATA_DIR="${DEMO_DATA_DIR:-/var/lib/quipu-demo}"
SEED_DIR="${DEMO_SEED_DIR:-$DATA_DIR/seed}"
SEED_DB="$SEED_DIR/quipu.db"
LIVE_DB="$DATA_DIR/quipu.db"
OWNER="${DEMO_OWNER:-quipu-demo:quipu-demo}"
HEALTH_URL="${DEMO_HEALTH_URL:-http://127.0.0.1:7741/healthz}"
BIN="${DEMO_BIN:-/usr/local/bin/quipu-demo}"
SEED_SCRIPT="${DEMO_SEED_SCRIPT:-/usr/local/share/quipu-demo/seed.sh}"
ADMIN_ENV="${DEMO_ADMIN_ENV:-/root/.config/quipu/demo-admin.env}"
RESEED_HOURS="${DEMO_RESEED_HOURS:-20}"

reseed() {
  [ -x "$SEED_SCRIPT" ] && [ -x "$BIN" ] && [ -r "$ADMIN_ENV" ] || return 1
  local tmp
  tmp="$(mktemp -d "$SEED_DIR/.reseed.XXXXXX")"
  if QUIPU_ADMIN_PASSWORD_FILE="$ADMIN_ENV" "$SEED_SCRIPT" "$BIN" "$tmp" >/dev/null 2>"$tmp/seed.log"; then
    chown "root:${OWNER#*:}" "$tmp/quipu.db"
    chmod 0640 "$tmp/quipu.db"
    mv -f "$tmp/quipu.db" "$SEED_DB"
    rm -rf "$tmp"
    echo "seed snapshot regenerated" >&2
    return 0
  fi
  echo "seed regeneration failed; keeping existing snapshot:" >&2
  tail -n 5 "$tmp/seed.log" >&2 || true
  rm -rf "$tmp"
  return 1
}

if [ ! -f "$SEED_DB" ] || [ -n "$(find "$SEED_DB" -mmin +$((RESEED_HOURS * 60)) 2>/dev/null)" ]; then
  reseed || true
fi

if [ ! -f "$SEED_DB" ]; then
  echo "seed database not found: $SEED_DB" >&2
  exit 1
fi

echo "stopping $SERVICE" >&2
systemctl stop "$SERVICE"

rm -f "${LIVE_DB}-wal" "${LIVE_DB}-shm"

tmp_db="$DATA_DIR/.quipu.db.reset.$$"
cp "$SEED_DB" "$tmp_db"
chown "$OWNER" "$tmp_db"
chmod 0600 "$tmp_db"
mv -f "$tmp_db" "$LIVE_DB"

echo "starting $SERVICE" >&2
systemctl start "$SERVICE"

for _ in $(seq 1 50); do
  if curl -fsS "$HEALTH_URL" >/dev/null 2>&1; then
    echo "demo reset complete and healthy ($HEALTH_URL)" >&2
    exit 0
  fi
  sleep 0.2
done

echo "demo service failed health check after reset: $HEALTH_URL" >&2
exit 1
