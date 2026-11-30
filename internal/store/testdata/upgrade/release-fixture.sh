#!/usr/bin/env bash
# Download a published quipu release and build its upgrade fixture.
#
#   release-fixture.sh <version> <out-root> [--gzip]
#
# Fetches quipu_<version>_<os>_<arch>.tar.gz and checksums.txt from the
# GitHub release v<version>, verifies the SHA-256, and runs seed.sh with the
# binary into <out-root>/v<version>/. With --gzip the database is compressed
# to quipu.db.gz, the form committed under internal/store/testdata/upgrade/.
set -euo pipefail

V="${1#v}"
ROOT="$2"
GZIP="${3:-}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac
asset="quipu_${V}_${os}_${arch}.tar.gz"
base="https://github.com/evilgaoshu/quipu/releases/download/v${V}"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
curl -fsSL -o "$TMP/$asset" "$base/$asset"
curl -fsSL -o "$TMP/checksums.txt" "$base/checksums.txt"
(cd "$TMP" && grep " ${asset}\$" checksums.txt | sha256sum -c -)
tar -xzf "$TMP/$asset" -C "$TMP" quipu

out="$ROOT/v$V"
rm -rf "$out"
bash "$HERE/seed.sh" "$TMP/quipu" "$out"
if [ "$GZIP" = "--gzip" ]; then
  gzip -9 -n -f "$out/quipu.db"
fi
