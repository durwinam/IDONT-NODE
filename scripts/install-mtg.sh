#!/usr/bin/env bash
set -euo pipefail

VERSION="${MTG_VERSION:-v2.3.0}"
DEST="${MTG_INSTALL_PATH:-/usr/local/bin/mtg}"
if ! command -v go >/dev/null 2>&1; then
  echo "Go is required to install mtg ${VERSION}." >&2
  exit 1
fi
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
GOBIN="$TMP" go install "github.com/9seconds/mtg/v2@${VERSION}"
if [[ ! -x "$TMP/mtg" ]]; then
  echo "mtg binary was not produced" >&2
  exit 1
fi
install -D -m 0755 "$TMP/mtg" "$DEST"
"$DEST" --version
