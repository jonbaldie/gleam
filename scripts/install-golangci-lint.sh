#!/bin/sh

set -eu

VERSION="2.13.2"
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)

case "$OS" in
  darwin|linux)
    ;;
  *)
    printf 'unsupported OS: %s\n' "$OS" >&2
    exit 1
    ;;
esac

case "$ARCH" in
  x86_64)
    ARCH="amd64"
    ;;
  arm64|aarch64)
    ARCH="arm64"
    ;;
  *)
    printf 'unsupported architecture: %s\n' "$ARCH" >&2
    exit 1
    ;;
esac

case "${OS}-${ARCH}" in
  darwin-amd64)
    EXPECTED_SHA256="8a13aaf9cbbb1dee52824e862cf0d0720e5bb97c1f4260d1e51623a09492b57b"
    ;;
  darwin-arm64)
    EXPECTED_SHA256="f4bf83f0b64f055c42b28fc9a38861839f69c096e61c788e72dfaae412011789"
    ;;
  linux-amd64)
    EXPECTED_SHA256="2277d43b98ec0054280f2ac26b53268bae97682444678a59a657dd565da021d6"
    ;;
  linux-arm64)
    EXPECTED_SHA256="a2a4e0065aa41be71f7c5ac90f271b61751331e5d04314e62afe4027855f0893"
    ;;
esac

ROOT_DIR=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
BIN_DIR=${BIN_DIR:-"$ROOT_DIR/bin"}
TMP_DIR=$(mktemp -d)
ARCHIVE="golangci-lint-${VERSION}-${OS}-${ARCH}.tar.gz"
URL="https://github.com/golangci/golangci-lint/releases/download/v${VERSION}/${ARCHIVE}"

cleanup() {
  rm -rf "$TMP_DIR"
}

trap cleanup EXIT INT TERM

mkdir -p "$BIN_DIR"
curl -sSfL "$URL" -o "$TMP_DIR/$ARCHIVE"
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL_SHA256=$(sha256sum "$TMP_DIR/$ARCHIVE" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL_SHA256=$(shasum -a 256 "$TMP_DIR/$ARCHIVE" | awk '{print $1}')
else
  printf 'sha256sum or shasum is required to verify %s\n' "$ARCHIVE" >&2
  exit 1
fi
if [ "$ACTUAL_SHA256" != "$EXPECTED_SHA256" ]; then
  printf 'checksum mismatch for %s\n' "$ARCHIVE" >&2
  exit 1
fi
tar -xzf "$TMP_DIR/$ARCHIVE" -C "$TMP_DIR"
install "$TMP_DIR/golangci-lint-${VERSION}-${OS}-${ARCH}/golangci-lint" "$BIN_DIR/golangci-lint"

printf 'installed %s\n' "$BIN_DIR/golangci-lint"
