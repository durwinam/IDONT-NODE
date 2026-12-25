#!/usr/bin/env bash
# Installs the rathole client used by MTProto tunnels on a Node that does not run from the Docker image.
set -euo pipefail
VERSION="${RATHOLE_VERSION:-v0.5.0}"
DEST="${RATHOLE_INSTALL_PATH:-/usr/local/bin/rathole}"
case "$(uname -m)" in
  x86_64|amd64)  ASSET="rathole-x86_64-unknown-linux-gnu.zip" ;;
  aarch64|arm64) ASSET="rathole-aarch64-unknown-linux-musl.zip" ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
for tool in curl unzip; do command -v "$tool" >/dev/null || { echo "$tool is required" >&2; exit 1; }; done
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
curl -fL --retry 3 -o "$TMP/r.zip" "${RATHOLE_URL:-https://github.com/rathole-org/rathole/releases/download/$VERSION/$ASSET}"
unzip -oq "$TMP/r.zip" -d "$TMP"
install -D -m 0755 "$TMP/rathole" "$DEST"
"$DEST" --version
