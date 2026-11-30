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
mkdir -p "$BIN_DIR"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

if [ -n "${GITHUB_TOKEN:-}" ]; then
  curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" "${BASE}/${ASSET}" -o "${TMP_DIR}/${ASSET}"
else
  curl -fsSL "${BASE}/${ASSET}" -o "${TMP_DIR}/${ASSET}"
fi

tar -xzf "${TMP_DIR}/${ASSET}" -C "$TMP_DIR"
install -m 0755 "${TMP_DIR}/npudash" "${BIN_DIR}/npudash"
exec "${BIN_DIR}/npudash" install "$@"
