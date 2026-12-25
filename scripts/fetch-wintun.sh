#!/usr/bin/env bash
# Fetch the genuine Wintun amd64 DLL into internal/wintundll/ for embedding.
# Run this before building the Windows binary. Requires curl + unzip.
set -euo pipefail

VERSION="${WINTUN_VERSION:-0.14.1}"
URL="https://www.wintun.net/builds/wintun-${VERSION}.zip"
# Hash of the pinned version; update it together with WINTUN_VERSION.
ZIP_SHA256="${WINTUN_ZIP_SHA256:-07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51}"

DEST_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/internal/wintundll"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "Downloading $URL"
curl -fSL -o "$TMP/wintun.zip" "$URL"

echo "${ZIP_SHA256}  ${TMP}/wintun.zip" | sha256sum -c -

unzip -o -q "$TMP/wintun.zip" -d "$TMP"
cp "$TMP/wintun/bin/amd64/wintun.dll" "$DEST_DIR/wintun_amd64.dll"

echo "Installed $DEST_DIR/wintun_amd64.dll"
sha256sum "$DEST_DIR/wintun_amd64.dll"
