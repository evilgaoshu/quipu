#!/bin/sh
# Quipu installer: https://quipumem.com/install.sh
#
#   curl -fsSL https://quipumem.com/install.sh | sh
#   curl -fsSL https://quipumem.com/install.sh | QUIPU_VERSION=1.0.0 sh
#
# Downloads a release archive from GitHub Releases, verifies its SHA-256
# against the release's checksums.txt, and installs the quipu binary into
# ~/.local/bin. It needs no root and never edits your shell configuration;
# if the directory is not on PATH it tells you what to add.
#
# Environment:
#   QUIPU_VERSION        version to install, e.g. 1.0.0 or v1.0.0 (default: latest release)
#   QUIPU_INSTALL_DIR    where to put the binary (default: ~/.local/bin)
#   QUIPU_DOWNLOAD_BASE  download the archive and checksums.txt from this URL
#                        prefix instead of the GitHub release (mirrors, testing)
#   QUIPU_OS, QUIPU_ARCH override the detected platform (linux|darwin|windows, amd64|arm64)
#
# If cosign is installed, the keyless signature of checksums.txt is verified
# as well.
#
# Source: https://github.com/evilgaoshu/quipu/blob/main/site/public/install.sh

set -eu

REPO="evilgaoshu/quipu"

say() { printf '%s\n' "$*"; }
err() { printf 'quipu install: %s\n' "$*" >&2; exit 1; }
has() { command -v "$1" >/dev/null 2>&1; }

# fetch URL FILE: download URL to FILE.
fetch() {
  # HTTPS only, including redirects. Plain http is allowed solely when the
  # caller explicitly points QUIPU_DOWNLOAD_BASE at an http:// mirror (e.g. a
  # local test server): over http the archive and checksums.txt could be
  # swapped together, so the checksum alone would not protect the download.
  proto='=https'
  case "${QUIPU_DOWNLOAD_BASE:-}" in http://*) proto='=https,http' ;; esac
  case "$1" in
    https://*) ;;
    http://*) [ "$proto" = '=https,http' ] || err "refusing non-HTTPS URL: $1" ;;
    *) err "unsupported URL: $1" ;;
  esac
  if has curl; then
    curl -fsSL --proto "$proto" --proto-redir "$proto" --retry 3 -o "$2" "$1"
  elif has wget; then
    if [ "$proto" = '=https' ]; then
      wget -q --https-only -O "$2" "$1"
    else
      wget -q -O "$2" "$1"
    fi
  else
    err "need curl or wget"
  fi
}

# latest_version: resolve the latest release tag from the github.com
# redirect (no API token or rate limit involved).
latest_version() {
  url="https://github.com/$REPO/releases/latest"
  if has curl; then
    loc=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$url") || return 1
  else
    loc=$(wget -S --spider "$url" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tail -n 1 | tr -d '\r') || return 1
  fi
  tag=${loc##*/}
  case "$tag" in
    v[0-9]*) printf '%s\n' "${tag#v}" ;;
    *) return 1 ;;
  esac
}

detect_os() {
  case "$(uname -s)" in
    Linux) echo linux ;;
    Darwin) echo darwin ;;
    MINGW* | MSYS* | CYGWIN* | Windows_NT) echo windows ;;
    *) err "unsupported operating system $(uname -s); download a binary from https://github.com/$REPO/releases" ;;
  esac
}

detect_arch() {
  m=$(uname -m)
  # An x86_64 shell under Rosetta on Apple silicon: install the native binary.
  if [ "$1" = darwin ] && [ "$m" = x86_64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
    m=arm64
  fi
  case "$m" in
    x86_64 | amd64) echo amd64 ;;
    aarch64 | arm64) echo arm64 ;;
    *) err "unsupported architecture $m; download a binary from https://github.com/$REPO/releases" ;;
  esac
}

sha256_of() {
  if has sha256sum; then
    sha256sum "$1" | cut -d ' ' -f 1
  elif has shasum; then
    shasum -a 256 "$1" | cut -d ' ' -f 1
  elif has openssl; then
    openssl dgst -sha256 -r "$1" | cut -d ' ' -f 1
  else
    err "need sha256sum, shasum or openssl to verify the download"
  fi
}

main() {
  os=${QUIPU_OS:-$(detect_os)}
  arch=${QUIPU_ARCH:-$(detect_arch "$os")}

  version=${QUIPU_VERSION:-latest}
  version=${version#v}
  if [ "$version" = latest ]; then
    [ -z "${QUIPU_DOWNLOAD_BASE:-}" ] || err "set QUIPU_VERSION together with QUIPU_DOWNLOAD_BASE"
    version=$(latest_version) || err "could not determine the latest release; set QUIPU_VERSION"
  fi

  ext=tar.gz
  bin=quipu
  if [ "$os" = windows ]; then
    ext=zip
    bin=quipu.exe
  fi
  archive="quipu_${version}_${os}_${arch}.${ext}"
  base=${QUIPU_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download/v$version}
  base=${base%/}

  dir=${QUIPU_INSTALL_DIR:-}
  if [ -z "$dir" ]; then
    [ -n "${HOME:-}" ] || err "HOME is not set; set QUIPU_INSTALL_DIR"
    dir="$HOME/.local/bin"
  fi

  tmp=$(mktemp -d 2>/dev/null || mktemp -d -t quipu)
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 130' INT TERM

  say "Installing quipu $version ($os/$arch) to $dir"
  fetch "$base/$archive" "$tmp/$archive" || err "download failed: $base/$archive"
  fetch "$base/checksums.txt" "$tmp/checksums.txt" || err "download failed: $base/checksums.txt"

  if has cosign && fetch "$base/checksums.txt.sigstore.json" "$tmp/checksums.txt.sigstore.json" 2>/dev/null; then
    cosign verify-blob --bundle "$tmp/checksums.txt.sigstore.json" \
      --certificate-identity-regexp "^https://github.com/$REPO/" \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com \
      "$tmp/checksums.txt" >/dev/null 2>&1 || err "cosign could not verify the signature of checksums.txt"
    say "Signature of checksums.txt verified with cosign"
  fi

  want=$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")
  [ -n "$want" ] || err "$archive is not listed in checksums.txt"
  got=$(sha256_of "$tmp/$archive")
  [ "$want" = "$got" ] || err "checksum mismatch for $archive (expected $want, got $got)"
  say "SHA-256 verified"

  mkdir -p "$tmp/x"
  if [ "$ext" = zip ]; then
    has unzip || err "need unzip"
    unzip -q "$tmp/$archive" -d "$tmp/x"
  else
    tar -xzf "$tmp/$archive" -C "$tmp/x"
  fi
  [ -f "$tmp/x/$bin" ] || err "$bin not found in $archive"

  mkdir -p "$dir" || err "cannot create $dir; set QUIPU_INSTALL_DIR"
  # Copy next to the target, then rename: replacing a running binary is safe.
  cp "$tmp/x/$bin" "$dir/.$bin.new" || err "cannot write to $dir; set QUIPU_INSTALL_DIR"
  chmod 755 "$dir/.$bin.new"
  mv -f "$dir/.$bin.new" "$dir/$bin"

  say ""
  "$dir/$bin" version 2>/dev/null || true
  say ""
  case ":${PATH:-}:" in
    *":$dir:"*) quipu="quipu" ;;
    *)
      quipu="$dir/$bin"
      say "$dir is not on your PATH. Add it to your shell profile, e.g.:"
      say "  export PATH=\"$dir:\$PATH\""
      say ""
      ;;
  esac
  say "Next steps (0 extra API keys, no QUIPU_API_KEY export needed):"
  say "  $quipu init                          # initialize ~/.quipu, local extraction & background service"
  say "  $quipu install claude-code           # connect Claude Code (or codex / gemini-cli)"
  say "  $quipu doctor                        # verify service, hooks, stdio MCP & extractor"
  say ""
  say "Docs: https://github.com/$REPO#quickstart"
}

main "$@"
