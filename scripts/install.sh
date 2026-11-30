#!/usr/bin/env sh
set -eu

REPO="${NPUDASH_REPO:-xingcanlee/npu-dashboard}"
BASE="${NPUDASH_RELEASE_BASE:-https://github.com/${REPO}/releases/latest/download}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  linux) OS="linux" ;;
  darwin) OS="darwin" ;;
  *) echo "Unsupported OS: $OS" >&2; exit 1 ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported arch: $ARCH" >&2; exit 1 ;;
esac

ASSET="npudash_${OS}_${ARCH}.tar.gz"
BIN_DIR="${HOME}/.local/bin"
DEST="${BIN_DIR}/npudash"
mkdir -p "$BIN_DIR"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

download_file() {
  if [ -n "${GITHUB_TOKEN:-}" ]; then
    curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" "$1" -o "$2"
  else
    curl -fsSL "$1" -o "$2"
  fi
}

compute_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print tolower($1)}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print tolower($NF)}'
  else
    echo "No SHA-256 tool found (sha256sum/shasum/openssl)" >&2
    return 1
  fi
}

download_file "${BASE}/${ASSET}" "${TMP_DIR}/${ASSET}"

if [ "${NPUDASH_SKIP_CHECKSUM:-}" != "1" ]; then
  download_file "${BASE}/checksums.txt" "${TMP_DIR}/checksums.txt"
  EXPECTED="$(awk -v asset="$ASSET" '{
    file = $2
    sub(/^\*/, "", file)
    n = split(file, parts, "/")
    if (parts[n] == asset) { print tolower($1); exit }
  }' "${TMP_DIR}/checksums.txt")"
  if [ -z "$EXPECTED" ]; then
    echo "SHA-256 checksum entry for ${ASSET} not found in checksums.txt" >&2
    exit 1
  fi
  ACTUAL="$(compute_sha256 "${TMP_DIR}/${ASSET}")"
  if [ "$ACTUAL" != "$EXPECTED" ]; then
    echo "SHA-256 checksum mismatch for ${ASSET}: expected ${EXPECTED}, got ${ACTUAL}" >&2
    exit 1
  fi
fi

tar -xzf "${TMP_DIR}/${ASSET}" -C "$TMP_DIR"

WAS_RUNNING=0
if [ -x "$DEST" ]; then
  if "$DEST" status --json 2>/dev/null | grep -Eq '"running"[[:space:]]*:[[:space:]]*true'; then
    WAS_RUNNING=1
  fi
  "$DEST" stop >/dev/null 2>&1 || true
fi

install -m 0755 "${TMP_DIR}/npudash" "${DEST}.new"
mv -f "${DEST}.new" "$DEST"

if [ "$#" -eq 0 ]; then
  if [ -n "${NPUDASH_INSTALL_ARGS:-}" ]; then
    # shellcheck disable=SC2086
    set -- ${NPUDASH_INSTALL_ARGS}
  else
    set -- --yes
  fi
fi

if [ "$WAS_RUNNING" -eq 1 ]; then
  HAS_START=0
  for arg in "$@"; do
    if [ "$arg" = "--start" ]; then
      HAS_START=1
      break
    fi
  done
  if [ "$HAS_START" -eq 0 ]; then
    set -- "$@" --start
  fi
fi

exec "$DEST" install "$@"
