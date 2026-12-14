#!/usr/bin/env bash
set -Eeuo pipefail
ORIGINAL_ARGS=("$@")
# This file may be executed normally or streamed through `bash -c ... @`.
# Under the streamed form BASH_SOURCE[0] can be empty or point to the literal
# argv0 (`@`), so never dereference it under `set -u` or assume it is a file.
SCRIPT_SOURCE="${BASH_SOURCE[0]:-}"
if [[ -n "$SCRIPT_SOURCE" && -f "$SCRIPT_SOURCE" ]]; then
  SCRIPT_DIR="$(cd -- "$(dirname -- "$SCRIPT_SOURCE")" && pwd)"
else
  SCRIPT_DIR="$(pwd -P)"
fi
VERSION=""
if [[ -f "$SCRIPT_DIR/PASARGUARDPRO_NODE_RELEASE" ]]; then
  VERSION="$(tr -d '\r\n' < "$SCRIPT_DIR/PASARGUARDPRO_NODE_RELEASE")"
fi
[[ "$VERSION" =~ ^0\.[0-9]+\.[0-9]+(-dev)?$ ]] || VERSION="0.2.1"
NODE_NAME="${NODE_INSTANCE_NAME:-itp-node}"
APP_NAME="$NODE_NAME"
APP_ROOT="${NODE_APP_ROOT:-/opt/$NODE_NAME}"
DATA_DIR="${NODE_DATA_DIR:-/var/lib/$NODE_NAME}"
CONFIG_DIR="${NODE_CONFIG_DIR:-/etc/$NODE_NAME}"
APP_USER="${NODE_USER:-$NODE_NAME}"
APP_GROUP="${NODE_GROUP:-$NODE_NAME}"
UPDATE_HELPER="/usr/local/sbin/idont-node-update-$NODE_NAME"
CORE_HELPER="/usr/local/sbin/idont-node-core-update-$NODE_NAME"
RESET_HELPER="/usr/local/sbin/idont-node-hard-reset-$NODE_NAME"
SUDOERS_FILE="/etc/sudoers.d/idont-node-$NODE_NAME-maintenance"
SOURCE_DIR=""
SERVICE_PORT=62050
API_PORT=62051
NODE_HOST=0.0.0.0
NODE_LISTEN_ADDRESSES="${NODE_LISTEN_ADDRESSES:-}"
NODE_LISTEN_ADDRESSES_SET=false
[[ -n "$NODE_LISTEN_ADDRESSES" ]] && NODE_LISTEN_ADDRESSES_SET=true
PUBLIC_ADDRESS="${NODE_PUBLIC_ADDRESS:-}"
PUBLIC_ADDRESS_SET=false
[[ -n "$PUBLIC_ADDRESS" ]] && PUBLIC_ADDRESS_SET=true
PANEL_ADDRESS="${NODE_PANEL_ADDRESS:-}"
ALLOW_PUBLIC_PORTS=false
XRAY_TAG="${NODE_XRAY_TAG:-v26.10.21}"
ASSUME_YES=false
UPDATE_MODE=false
SERVICE_PORT_SET=false
API_PORT_SET=false
NODE_HOST_SET=false
SERVICE_PROTOCOL="grpc"
SERVICE_PROTOCOL_SET=false
API_KEY_INPUT=""
API_KEY_SET=false
CERT_SOURCE_PATH=""
KEY_SOURCE_PATH=""
SELF_SIGNED=false
ENABLE_AT_BOOT=true
SAN_ENTRIES=""

log(){ printf '\033[1;34m[IDONT-NODE]\033[0m %s\n' "$*"; }
warn(){ printf '\033[1;33m[WARNING]\033[0m %s\n' "$*" >&2; }
fail(){ printf '\033[1;31m[ERROR]\033[0m %s\n' "$*" >&2; exit 1; }

# GeoIP/GeoSite pins are owned by the installer rather than Makefile targets.
# This keeps bootstrap installs working even when GitHub's version-tag archive
# contains an older Makefile that has no install_geofiles target.
install_xray_geofiles(){
  local geo_tag="202610202206"
  local geo_repo="Loyalsoldier/v2ray-rules-dat"
  local geoip_sha="4a1b1eddabf5614fa51dd93ac0498856cb82dd65933cd6d6d5890d8c7bb5e902"
  local geosite_sha="9a4f9f84cf6201cf135afbc9d67190359cdc28e4e02e2e9f3e2b359cac317ed2"
  local geo_dir stage url status
  command -v sha256sum >/dev/null 2>&1 || fail "sha256sum is required to verify Xray GeoIP/GeoSite assets."
  [[ -x /usr/local/bin/xray ]] || fail "Xray binary is missing; cannot validate GeoIP/GeoSite assets."

  geo_dir="/usr/local/share/xray"
  install -d -m 0755 "$geo_dir"
  stage="$(mktemp -d "$geo_dir/.idont-geofiles.XXXXXX")"
  url="https://github.com/${geo_repo}/releases/download/${geo_tag}"
  log "Downloading pinned GeoIP/GeoSite assets from ${geo_repo} (${geo_tag})..."

  cleanup_geofiles(){ [[ -z "${stage:-}" || ! -d "$stage" ]] || rm -rf -- "$stage"; }
  trap 'cleanup_geofiles; cleanup_installer_tmp' EXIT

  local name expected actual attempt downloaded
  for name in geoip.dat geosite.dat; do
    if [[ "$name" == geoip.dat ]]; then expected="$geoip_sha"; else expected="$geosite_sha"; fi
    downloaded=false
    for attempt in 1 2 3; do
      if curl -fsSL --retry 2 --retry-delay 2 "$url/$name" -o "$stage/$name"; then
        downloaded=true
        break
      fi
      warn "Download of $name failed (attempt $attempt/3)."
      sleep 2
    done
    [[ "$downloaded" == true && -s "$stage/$name" ]] || fail "Could not download a non-empty $name from $url."
    actual="$(sha256sum "$stage/$name" | awk '{print tolower($1)}')"
    [[ "$actual" == "${expected,,}" ]] || fail "SHA256 mismatch for $name: received $actual, expected ${expected,,}. Existing installed GeoIP/GeoSite files were not replaced."
    log "$name checksum verified."
  done

  # Validate the downloaded pair before replacing the currently installed pair.
  # Keep this probe config inside the installer so older tagged source archives
  # do not need to ship testdata/geofiles-check.json.
  cat > "$stage/geofiles-check.json" <<'GEOFILES_CHECK_CONFIG'
{
  "log": {"loglevel": "warning"},
  "outbounds": [
    {"tag": "direct", "protocol": "freedom"},
    {"tag": "block", "protocol": "blackhole"}
  ],
  "routing": {
    "rules": [
      {"ip": ["geoip:private", "geoip:us", "geoip:de", "geoip:nl", "geoip:gb", "geoip:fr", "geoip:fi", "geoip:tr", "geoip:ae", "geoip:ir", "geoip:ru", "geoip:cn", "geoip:cloudflare", "geoip:telegram"], "outboundTag": "direct"},
      {"domain": ["geosite:category-ads-all", "geosite:category-ir", "geosite:category-gov-ir", "geosite:private", "geosite:google", "geosite:openai", "geosite:netflix", "geosite:telegram", "geosite:speedtest", "geosite:cn", "geosite:geolocation-!cn", "geosite:gfw", "geosite:win-spy"], "outboundTag": "block"}
    ]
  }
}
GEOFILES_CHECK_CONFIG
  status=0
  local xray_output
  xray_output="$(XRAY_LOCATION_ASSET="$stage" /usr/local/bin/xray run -test -c "$stage/geofiles-check.json" 2>&1)" || status=$?
  printf '%s\n' "$xray_output"
  if [[ "$status" -ne 0 ]] || [[ "$xray_output" != *"Configuration OK"* ]]; then
    fail "Downloaded GeoIP/GeoSite files failed Xray validation. Existing installed files were not replaced."
  fi

  # Same-filesystem renames keep each final file replacement atomic.
  chmod 0644 "$stage/geoip.dat" "$stage/geosite.dat"
  mv -f -- "$stage/geoip.dat" "$geo_dir/geoip.dat"
  mv -f -- "$stage/geosite.dat" "$geo_dir/geosite.dat"
  chown root:root "$geo_dir/geoip.dat" "$geo_dir/geosite.dat"
  chmod 0644 "$geo_dir/geoip.dat" "$geo_dir/geosite.dat"
  [[ -s "$geo_dir/geoip.dat" && -s "$geo_dir/geosite.dat" ]] || fail "GeoIP/GeoSite installation verification failed in $geo_dir."
  log "GeoIP and GeoSite installed and verified in $geo_dir."
  rm -rf -- "$stage"
  stage=""
}
cleanup_installer_tmp(){
  [[ -z "${BUILD_STAGE_DIR:-}" || ! -d "$BUILD_STAGE_DIR" ]] || rm -rf -- "$BUILD_STAGE_DIR"
  [[ -z "${SOURCE_BOOTSTRAP_DIR:-}" || ! -d "$SOURCE_BOOTSTRAP_DIR" ]] || rm -rf -- "$SOURCE_BOOTSTRAP_DIR"
  [[ -z "${GO_BOOTSTRAP_DIR:-}" || ! -d "$GO_BOOTSTRAP_DIR" ]] || rm -rf -- "$GO_BOOTSTRAP_DIR"
  [[ -z "${GO_TOOLCHAIN_STAGE:-}" || ! -d "$GO_TOOLCHAIN_STAGE" ]] || rm -rf -- "$GO_TOOLCHAIN_STAGE"
  [[ -z "${XRAY_INSTALLER:-}" || ! -f "$XRAY_INSTALLER" ]] || rm -f -- "$XRAY_INSTALLER"
}
trap cleanup_installer_tmp EXIT
usage(){ cat <<'HELP'
IDONT-NODE installer
Usage: sudo bash install.sh [options]
  --name NAME          Instance name (default itp-node)
  --source-dir PATH    Node source directory
  --app-root PATH      Install root (default /opt/<name>)
  --data-dir PATH      Persistent runtime data (default /var/lib/<name>)
  --service-port PORT  Panel RPC/REST port (default 62050)
  --api-port PORT      MTProto management API port (interactive prompt; suggested default 62051)
  --node-host IP       Legacy single listen address (default 0.0.0.0)
  --listen-addresses IP[,IP...]  Bind only to these local interface IPs; supports loopback + VPS/WARP IPs
  --public-address IP_OR_DNS  Address used by the Panel; included in the TLS certificate
  --panel-address IP_OR_CIDR  Optional trusted Panel IP/CIDR; restricts UFW rules when supplied
  --allow-public-ports        Legacy compatibility flag; no network-policy choice is required
  --api-key UUID               Set the Node API key (otherwise prompted/generated)
  --use-rest                   Use REST instead of the default gRPC protocol
  --use-grpc                   Use the default gRPC protocol
  --cert-path PATH             Use an existing public TLS certificate
  --key-path PATH              Use its matching private key
  --self-signed                 Generate a self-signed TLS certificate (default)
  --san-entries ENTRIES        Additional certificate SAN entries (comma separated)
  --xray-tag TAG                Pin Xray release (default v26.10.21)
  --update             Build and activate a new Node release without changing Xray/MTG, TLS or firewall policy
  --yes                Non-interactive mode
  -h, --help           Show this help
Node is installed independently from Panel and does not install a database.
HELP
}

# The documented bootstrap syntax uses: bash -c "<installer>" @ install [options].
# Accept the optional install verb while retaining plain `bash install.sh` support.
if [[ "${1:-}" == "install" ]]; then shift; fi
while (($#)); do
  case "$1" in
    --name) [[ $# -ge 2 ]] || fail "--name requires an instance name"; NODE_NAME="$2"; shift 2 ;;
    --source-dir) [[ $# -ge 2 ]] || fail "--source-dir requires a path"; SOURCE_DIR="$2"; shift 2 ;;
    --app-root) [[ $# -ge 2 ]] || fail "--app-root requires a path"; APP_ROOT="$2"; shift 2 ;;
    --data-dir) [[ $# -ge 2 ]] || fail "--data-dir requires a path"; DATA_DIR="$2"; shift 2 ;;
    --service-port) [[ $# -ge 2 ]] || fail "--service-port requires a port"; SERVICE_PORT="$2"; SERVICE_PORT_SET=true; shift 2 ;;
    --api-port) [[ $# -ge 2 ]] || fail "--api-port requires a port"; API_PORT="$2"; API_PORT_SET=true; shift 2 ;;
    --node-host) [[ $# -ge 2 ]] || fail "--node-host requires an IP"; NODE_HOST="$2"; NODE_HOST_SET=true; shift 2 ;;
    --listen-addresses) [[ $# -ge 2 ]] || fail "--listen-addresses requires a comma-separated IP list"; NODE_LISTEN_ADDRESSES="$2"; NODE_LISTEN_ADDRESSES_SET=true; shift 2 ;;
    --public-address) [[ $# -ge 2 ]] || fail "--public-address requires an IP or DNS name"; PUBLIC_ADDRESS="$2"; PUBLIC_ADDRESS_SET=true; shift 2 ;;
    --panel-address) [[ $# -ge 2 ]] || fail "--panel-address requires an IP or CIDR"; PANEL_ADDRESS="$2"; shift 2 ;;
    --allow-public-ports) ALLOW_PUBLIC_PORTS=true; shift ;;
    --api-key) [[ $# -ge 2 ]] || fail "--api-key requires a UUID"; API_KEY_INPUT="$2"; API_KEY_SET=true; shift 2 ;;
    --use-rest) SERVICE_PROTOCOL=rest; SERVICE_PROTOCOL_SET=true; shift ;;
    --use-grpc) SERVICE_PROTOCOL=grpc; SERVICE_PROTOCOL_SET=true; shift ;;
    --cert-path) [[ $# -ge 2 ]] || fail "--cert-path requires a path"; CERT_SOURCE_PATH="$2"; shift 2 ;;
    --key-path) [[ $# -ge 2 ]] || fail "--key-path requires a path"; KEY_SOURCE_PATH="$2"; shift 2 ;;
    --self-signed) SELF_SIGNED=true; shift ;;
    --san-entries) [[ $# -ge 2 ]] || fail "--san-entries requires a value"; SAN_ENTRIES="$2"; shift 2 ;;
    --xray-tag) [[ $# -ge 2 ]] || fail "--xray-tag requires a release tag"; XRAY_TAG="$2"; shift 2 ;;
    --update) UPDATE_MODE=true; shift ;;
    --yes|-y) ASSUME_YES=true; shift ;;
    -h|--help) usage; exit 0 ;;
    *) fail "Unknown argument: $1" ;;
  esac
done

if [[ "$NODE_HOST_SET" == true ]]; then
  [[ "$NODE_LISTEN_ADDRESSES_SET" != true ]] || fail "Use either --node-host or --listen-addresses, not both."
  NODE_LISTEN_ADDRESSES="$NODE_HOST"
  NODE_LISTEN_ADDRESSES_SET=true
fi

[[ "$NODE_NAME" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,29}$ ]] || fail "Invalid instance name. Use 1-30 letters, digits, dot, underscore or hyphen; first character must be alphanumeric."
APP_NAME="$NODE_NAME"
[[ -n "${NODE_APP_ROOT:-}" || "$APP_ROOT" != "/opt/itp-node" ]] || APP_ROOT="/opt/$NODE_NAME"
[[ -n "${NODE_DATA_DIR:-}" || "$DATA_DIR" != "/var/lib/itp-node" ]] || DATA_DIR="/var/lib/$NODE_NAME"
[[ -n "${NODE_CONFIG_DIR:-}" || "$CONFIG_DIR" != "/etc/itp-node" ]] || CONFIG_DIR="/etc/$NODE_NAME"
[[ -n "${NODE_USER:-}" || "$APP_USER" != "itp-node" ]] || APP_USER="$NODE_NAME"
[[ -n "${NODE_GROUP:-}" || "$APP_GROUP" != "itp-node" ]] || APP_GROUP="$NODE_NAME"
UPDATE_HELPER="/usr/local/sbin/idont-node-update-$NODE_NAME"
CORE_HELPER="/usr/local/sbin/idont-node-core-update-$NODE_NAME"
RESET_HELPER="/usr/local/sbin/idont-node-hard-reset-$NODE_NAME"
SUDOERS_FILE="/etc/sudoers.d/idont-node-$NODE_NAME-maintenance"

if [[ -n "$CERT_SOURCE_PATH" && -z "$KEY_SOURCE_PATH" ]] || [[ -z "$CERT_SOURCE_PATH" && -n "$KEY_SOURCE_PATH" ]]; then
  fail "--cert-path and --key-path must be supplied together."
fi
if [[ "$API_KEY_SET" == true ]]; then
  if ! [[ "$API_KEY_INPUT" =~ ^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$ ]] || [[ "${API_KEY_INPUT,,}" == "00000000-0000-0000-0000-000000000000" ]]; then
    fail "--api-key must be a valid non-zero UUID."
  fi
fi

if [[ $EUID -ne 0 ]]; then
  command -v sudo >/dev/null 2>&1 || fail "Root privileges required. Run with sudo."
  exec sudo -E bash "$0" "${ORIGINAL_ARGS[@]}"
fi
for value in "$SERVICE_PORT" "$API_PORT"; do
  [[ "$value" =~ ^[0-9]+$ ]] && (( value >= 1 && value <= 65535 )) || fail "Invalid port: $value"
done
[[ "$APP_ROOT" = /* && "$DATA_DIR" = /* && "$CONFIG_DIR" = /* ]] || fail "All install paths must be absolute."
# Older releases let the service account own these directories, which allowed it
# to swap files that root later executes or chowns. Take ownership back first.
for dir in "$APP_ROOT" "$CONFIG_DIR" "$DATA_DIR" "$DATA_DIR/certs" "$DATA_DIR/generated" "$DATA_DIR/logs" "$APP_ROOT/releases" "$CONFIG_DIR/.env"; do
  [[ ! -L "$dir" ]] || fail "Refusing to continue: $dir must not be a symbolic link."
done
for dir in "$APP_ROOT" "$CONFIG_DIR" "$DATA_DIR" "$DATA_DIR/certs"; do
  if [[ -d "$dir" ]]; then chown root "$dir"; chmod go-w "$dir"; fi
done
if [[ -d "$APP_ROOT/releases" ]]; then chown -R root "$APP_ROOT/releases"; chmod -R go-w "$APP_ROOT/releases"; fi
SOURCE_DIR="${SOURCE_DIR:-$SCRIPT_DIR}"
# When invoked directly from the documented curl | bash -c bootstrap, only this
# installer file is streamed. Fetch the complete matching repository source so
# the build and the root-owned per-instance updater snapshot are self-contained.
if [[ ! -f "$SOURCE_DIR/go.mod" || ! -f "$SOURCE_DIR/Makefile" || ! -d "$SOURCE_DIR/cmd/node" ]]; then
  command -v curl >/dev/null 2>&1 || fail "curl is required to fetch the IDONT-NODE source archive."
  command -v tar >/dev/null 2>&1 || fail "tar is required to extract the IDONT-NODE source archive."
  SOURCE_BOOTSTRAP_DIR="$(mktemp -d /tmp/idont-node-source.XXXXXX)"
  SOURCE_ARCHIVE="$SOURCE_BOOTSTRAP_DIR/source.tar.gz"
  log "Fetching the complete IDONT-NODE source tree from GitHub..."
  if ! curl -fsSL --retry 2 --retry-delay 2 "https://github.com/durwinam/IDONT-NODE/archive/refs/tags/v${VERSION}.tar.gz" -o "$SOURCE_ARCHIVE"; then
    warn "Release tag v${VERSION} is not available; falling back to the main branch archive."
    curl -fsSL --retry 3 --retry-delay 2 "https://github.com/durwinam/IDONT-NODE/archive/refs/heads/main.tar.gz" -o "$SOURCE_ARCHIVE" || fail "Could not download IDONT-NODE source from the release tag or main branch."
  fi
  tar -xzf "$SOURCE_ARCHIVE" -C "$SOURCE_BOOTSTRAP_DIR"
  SOURCE_DIR="$(find "$SOURCE_BOOTSTRAP_DIR" -mindepth 1 -maxdepth 1 -type d -name 'IDONT-NODE-*' -print -quit)"
  [[ -n "$SOURCE_DIR" && -f "$SOURCE_DIR/go.mod" && -f "$SOURCE_DIR/Makefile" && -d "$SOURCE_DIR/cmd/node" ]] || fail "Downloaded archive does not contain a complete IDONT-NODE source tree."
  SOURCE_VERSION="$(tr -d '\r\n' < "$SOURCE_DIR/PASARGUARDPRO_NODE_RELEASE" 2>/dev/null || true)"
  [[ "$SOURCE_VERSION" == "$VERSION" ]] || fail "Downloaded source version ${SOURCE_VERSION:-unknown} does not match installer version $VERSION. Refusing to install an unverified version."
fi
SOURCE_DIR="$(realpath "$SOURCE_DIR")"
ENV_FILE="$CONFIG_DIR/.env"
if [[ "$UPDATE_MODE" == true ]]; then
  [[ -s "$ENV_FILE" && -L "$APP_ROOT/current" && -x "$APP_ROOT/current/bin/pasarguard-node" ]] || fail "Cannot update: an existing Node installation, current release and environment file are required."
  [[ -f "/etc/systemd/system/${APP_NAME}.service" ]] || fail "Cannot update: systemd service ${APP_NAME} is not installed."
fi
read_env_value(){ sed -nE "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*([^#]+).*$/\1/p" "$ENV_FILE" | tail -n1 | tr -d "\"'[:space:]"; }
CERT_FILE="$DATA_DIR/certs/ssl_cert.pem"
KEY_FILE="$DATA_DIR/certs/ssl_key.pem"
GENERATED_CONFIG_PATH="$DATA_DIR/generated/"
if [[ -f "$ENV_FILE" ]]; then
  [[ "$SERVICE_PORT_SET" == true ]] || SERVICE_PORT="$(read_env_value SERVICE_PORT || true)"
  [[ -n "$SERVICE_PORT" ]] || SERVICE_PORT=62050
  [[ "$API_PORT_SET" == true ]] || API_PORT="$(read_env_value API_PORT || true)"
  [[ -n "$API_PORT" ]] || API_PORT=62051
  if [[ "$NODE_LISTEN_ADDRESSES_SET" != true && "$NODE_HOST_SET" != true ]]; then
    NODE_LISTEN_ADDRESSES="$(read_env_value NODE_LISTEN_ADDRESSES || true)"
    if [[ -z "$NODE_LISTEN_ADDRESSES" ]]; then
      NODE_LISTEN_ADDRESSES="$(read_env_value NODE_HOST || true)"
    fi
  fi
  if [[ -z "$NODE_LISTEN_ADDRESSES" ]]; then
    if [[ "$NODE_HOST_SET" != true ]]; then
      NODE_HOST="$(read_env_value NODE_HOST || true)"
    fi
    if [[ -z "$NODE_HOST" && "$UPDATE_MODE" == true ]]; then
      NODE_HOST=0.0.0.0
    fi
    if [[ -n "$NODE_HOST" && ( -f "$ENV_FILE" || "$NODE_HOST_SET" == true ) ]]; then
      NODE_LISTEN_ADDRESSES="$NODE_HOST"
    fi
  fi
  CERT_FILE="$(read_env_value SSL_CERT_FILE || true)"
  KEY_FILE="$(read_env_value SSL_KEY_FILE || true)"
  GENERATED_CONFIG_PATH="$(read_env_value GENERATED_CONFIG_PATH || true)"
  [[ -n "$CERT_FILE" ]] || CERT_FILE="$DATA_DIR/certs/ssl_cert.pem"
  [[ -n "$KEY_FILE" ]] || KEY_FILE="$DATA_DIR/certs/ssl_key.pem"
  [[ -n "$GENERATED_CONFIG_PATH" ]] || GENERATED_CONFIG_PATH="$DATA_DIR/generated/"
fi
EXISTING_SERVICE_PORT="$SERVICE_PORT"
EXISTING_API_PORT="$API_PORT"
for value in "$SERVICE_PORT" "$API_PORT"; do
  [[ "$value" =~ ^[0-9]+$ ]] && (( value >= 1 && value <= 65535 )) || fail "Invalid port in installer arguments or existing Node environment: $value"
done
[[ -f "$SOURCE_DIR/go.mod" && -f "$SOURCE_DIR/Makefile" && -f "$SOURCE_DIR/PASARGUARDPRO_NODE_RELEASE" && -f "$SOURCE_DIR/backend/backend.go" && -f "$SOURCE_DIR/controller/controller.go" && -f "$SOURCE_DIR/update.sh" && -f "$SOURCE_DIR/cmd/node/main.go" ]] || fail "Incomplete IDONT-NODE source tree: $SOURCE_DIR"
SOURCE_VERSION="$(tr -d '\r\n' < "$SOURCE_DIR/PASARGUARDPRO_NODE_RELEASE")"
[[ "$SOURCE_VERSION" == "$VERSION" ]] || fail "Source version ${SOURCE_VERSION:-unknown} does not match installer version $VERSION. Refusing to mix installer and source versions."

[[ -r /etc/os-release ]] || fail "Cannot detect Linux distribution."
. /etc/os-release
case "${ID:-}:${ID_LIKE:-}" in
  ubuntu:*|debian:*|*:*debian*) PACKAGE_FAMILY=debian ;;
  rhel:*|rocky:*|almalinux:*|ol:*|centos:*|fedora:*|*:*rhel*|*:*fedora*) PACKAGE_FAMILY=rpm ;;
  *) fail "Unsupported distribution: ${PRETTY_NAME:-unknown}. Supported: Ubuntu/Debian and RHEL-family." ;;
esac
case "$(uname -m)" in x86_64) GOARCH=amd64 ;; aarch64|arm64) GOARCH=arm64 ;; *) fail "Unsupported architecture: $(uname -m)." ;; esac
command -v systemctl >/dev/null 2>&1 || fail "A systemd-based Linux server is required."

if [[ "$UPDATE_MODE" != true && -L "$APP_ROOT/current" && "$ASSUME_YES" != true ]]; then
  read -r -p "Node is already installed. Do you want to override the previous installation? (y/n) " answer
  [[ "$answer" =~ ^[Yy]$ ]] || fail "Aborted installation."
fi

if [[ "$UPDATE_MODE" == true ]]; then
  log "Checking existing build and maintenance prerequisites; package and firewall state will be preserved..."
  command -v go >/dev/null 2>&1 || fail "Go is required to build the Node update."
  command -v openssl >/dev/null 2>&1 || fail "OpenSSL is required to validate the existing TLS key pair."
  command -v python3 >/dev/null 2>&1 || fail "Python 3 is required for address validation."
  command -v curl >/dev/null 2>&1 || fail "curl is required for the Xray core updater."
  command -v systemd-run >/dev/null 2>&1 || fail "systemd-run is required for safe background maintenance tasks."
  if ! command -v sudo >/dev/null 2>&1; then
    log "Installing the missing sudo runtime dependency required by the Node maintenance API..."
    if [[ "$PACKAGE_FAMILY" == debian ]]; then
      apt-get update
      apt-get install -y --no-install-recommends sudo
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y sudo
    else
      yum install -y sudo
    fi
  fi
  command -v sudo >/dev/null 2>&1 || fail "sudo is required by the Node maintenance API; installation failed."
  [[ -x /usr/local/bin/xray && -s /usr/local/share/xray/geoip.dat && -s /usr/local/share/xray/geosite.dat ]] || fail "Existing Xray binary/assets are incomplete; repair them with a planned maintenance install before updating Node."
  [[ -x /usr/local/bin/mtg ]] || fail "Existing MTG binary is missing; repair it before updating Node."
else
  log "Installing Node build/runtime prerequisites..."
  if [[ "$PACKAGE_FAMILY" == debian ]]; then
    export DEBIAN_FRONTEND=noninteractive
    NODE_REQUIRED_PACKAGES=(ca-certificates curl git make gcc g++ tar gzip openssl sudo wireguard wireguard-tools nftables iproute2 procps golang-go python3)
    NODE_MISSING_PACKAGES=()
    for package in "${NODE_REQUIRED_PACKAGES[@]}"; do
      dpkg-query -W -f='${db:Status-Status}' "$package" 2>/dev/null | grep -qx installed || NODE_MISSING_PACKAGES+=("$package")
    done
    if ((${#NODE_MISSING_PACKAGES[@]})); then
      log "Installing missing Node prerequisites: ${NODE_MISSING_PACKAGES[*]}"
      APT_REFRESH_STAMP="/var/lib/pasarguardpro-install/apt-update.stamp"
      install -d -m 0755 "$(dirname "$APT_REFRESH_STAMP")"
      if [[ ! -f "$APT_REFRESH_STAMP" ]] || find "$APT_REFRESH_STAMP" -mmin +240 -print -quit | grep -q .; then
        apt-get update
        touch "$APT_REFRESH_STAMP"
      else
        log "Reusing the recent APT metadata refresh from the Panel installer."
      fi
      apt-get install -y --no-install-recommends "${NODE_MISSING_PACKAGES[@]}"
    else
      log "All Node host prerequisites are already installed; skipping redundant APT update."
    fi
  else
    if command -v dnf >/dev/null 2>&1; then
      dnf install -y ca-certificates curl git make gcc gcc-c++ tar gzip openssl sudo wireguard-tools nftables iproute procps-ng golang python3
    else
      yum install -y ca-certificates curl git make gcc gcc-c++ tar gzip openssl sudo wireguard-tools nftables iproute procps-ng golang python3
    fi
  fi
  command -v go >/dev/null 2>&1 || fail "Go installation failed."
  command -v sudo >/dev/null 2>&1 || fail "sudo is required by the upstream Xray installer."
fi

# Apply conservative Linux TCP throughput tuning when the running kernel supports BBR.
# This affects TCP transports (e.g. VLESS/VMess/Trojan over TCP); UDP congestion control
# remains protocol-specific and is intentionally not changed here.
if [[ "${IDONT_NODE_SKIP_BBR:-0}" != "1" ]] && command -v sysctl >/dev/null 2>&1; then
  AVAILABLE_CC="$(sysctl -n net.ipv4.tcp_available_congestion_control 2>/dev/null || true)"
  if grep -qw bbr <<<"$AVAILABLE_CC"; then
    install -d -m 0755 /etc/sysctl.d
    BBR_CONFIG=/etc/sysctl.d/99-idont-node-performance.conf
    if [[ ! -e "$BBR_CONFIG" ]]; then
      cat > "$BBR_CONFIG" <<'BBRCONF'
# IDONT-NODE: conservative TCP throughput tuning (Linux BBR + fair queueing).
net.core.default_qdisc=fq
net.ipv4.tcp_congestion_control=bbr
BBRCONF
      chmod 0644 "$BBR_CONFIG"
    fi
    if sysctl --system >/dev/null 2>&1; then
      log "Enabled Linux BBR + fq for supported TCP traffic."
    else
      warn "Could not apply BBR/fq sysctl settings; existing host networking settings were left in place."
    fi
  else
    warn "This kernel does not advertise BBR; leaving congestion control unchanged."
  fi
fi

if [[ -z "$PUBLIC_ADDRESS" ]]; then
  PUBLIC_ADDRESS="$(curl -4fsS --max-time 5 https://ifconfig.io 2>/dev/null || true)"
fi
if [[ -z "$PUBLIC_ADDRESS" ]]; then
  PUBLIC_ADDRESS="$(curl -6fsS --max-time 5 https://ifconfig.io 2>/dev/null || true)"
fi
if [[ -z "$PUBLIC_ADDRESS" ]]; then
  PUBLIC_ADDRESS="127.0.0.1"
  warn "Could not detect the public Node address. The generated certificate will cover localhost/loopback only; set --public-address before connecting remotely."
fi
if [[ -z "$NODE_LISTEN_ADDRESSES" ]]; then
  PRIMARY_BIND_IP="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i=1;i<=NF;i++) if ($i=="src") {print $(i+1); exit}}' || true)"
  if [[ -n "$PRIMARY_BIND_IP" ]]; then
    NODE_LISTEN_ADDRESSES="127.0.0.1,$PRIMARY_BIND_IP"
  else
    NODE_LISTEN_ADDRESSES="127.0.0.1"
    warn "Could not detect a local VPS interface IP. Node will bind to loopback only; specify --listen-addresses to enable Panel connectivity."
  fi
fi
NODE_HOST="${NODE_LISTEN_ADDRESSES%%,*}"
python3 - "$PUBLIC_ADDRESS" <<'PYADDRESS'
import ipaddress, re, sys
value = sys.argv[1].strip()
try:
    ipaddress.ip_address(value)
except ValueError:
    if not re.fullmatch(r"(?=.{1,253}$)(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?", value):
        raise SystemExit("PUBLIC_ADDRESS must be a valid IP address or DNS name")
PYADDRESS

python3 - "$NODE_LISTEN_ADDRESSES" <<'PYVALIDATE'
import ipaddress, sys
parts = [p.strip() for p in sys.argv[1].split(",")]
if not parts or any(not p for p in parts):
    raise SystemExit("NODE_LISTEN_ADDRESSES must be a comma-separated list of IP addresses")
addresses = []
for value in parts:
    if value.lower() == "localhost":
        value = "127.0.0.1"
    try:
        addresses.append(ipaddress.ip_address(value))
    except ValueError:
        raise SystemExit(f"Invalid local listen IP: {value}")
if any(a.is_unspecified for a in addresses) and len({str(a) for a in addresses}) > 1:
    raise SystemExit("Do not mix 0.0.0.0/:: wildcard with specific listen IPs")
PYVALIDATE
python3 - "$NODE_LISTEN_ADDRESSES" <<'PYLOCAL'
import ipaddress, json, subprocess, sys
values = [v.strip() for v in sys.argv[1].split(",")]
try:
    interfaces = json.loads(subprocess.check_output(["ip", "-j", "address", "show"], text=True))
except Exception as exc:
    raise SystemExit(f"Could not inspect local interface addresses: {exc}")
assigned = {"127.0.0.1", "::1"}
for interface in interfaces:
    for info in interface.get("addr_info", []):
        local = info.get("local")
        if local:
            assigned.add(local.split("%", 1)[0])
for value in values:
    if value.lower() == "localhost":
        value = "127.0.0.1"
    addr = ipaddress.ip_address(value.split("%", 1)[0])
    if addr.is_unspecified:
        continue
    if str(addr) not in assigned:
        raise SystemExit(f"Listen address {value} is not assigned to a local interface. Add/activate the VPS or WARP interface first, or choose another IP.")
PYLOCAL
if [[ -n "$PANEL_ADDRESS" ]]; then
  python3 - "$PANEL_ADDRESS" <<'PYVALIDATE'
import ipaddress, sys
try:
    ipaddress.ip_network(sys.argv[1], strict=False)
except ValueError:
    raise SystemExit("--panel-address must be a valid IPv4/IPv6 address or CIDR")
PYVALIDATE
fi
[[ "$XRAY_TAG" =~ ^v?[0-9A-Za-z][0-9A-Za-z._-]*$ ]] || fail "Invalid Xray release tag: $XRAY_TAG"

printf '\033[1;36m================================\033[0m\n'
printf '\033[1;36mInstalling IDONT-NODE\033[0m\n'
printf '\033[1;36mVersion: %s\033[0m\n' "$VERSION"
printf '\033[1;36m================================\033[0m\n'
log "Binary/config: $APP_ROOT / $CONFIG_DIR"
log "Runtime data:  $DATA_DIR"
log "Listen addresses: $NODE_LISTEN_ADDRESSES"
log "WireGuard routing support requires kernel WireGuard support and CAP_NET_ADMIN."

CERT_SAN="DNS:localhost,IP:127.0.0.1"
while IFS= read -r listen_ip; do
  [[ "$listen_ip" == "0.0.0.0" || "$listen_ip" == "::" || "$listen_ip" == "127.0.0.1" || "$listen_ip" == *%* ]] && continue
  CERT_SAN+=",IP:$listen_ip"
done < <(python3 - "$NODE_LISTEN_ADDRESSES" <<'PYSAN'
import ipaddress, sys
for raw in sys.argv[1].split(","):
    value = raw.strip()
    if value.lower() == "localhost":
        value = "127.0.0.1"
    try:
        addr = ipaddress.ip_address(value)
    except ValueError:
        continue
    if not addr.is_unspecified:
        print(addr)
PYSAN
)

KEY_EXISTS=false
CERT_EXISTS=false
[[ -e "$KEY_FILE" ]] && KEY_EXISTS=true
[[ -e "$CERT_FILE" ]] && CERT_EXISTS=true
if [[ "$KEY_EXISTS" != "$CERT_EXISTS" ]]; then
  fail "Node TLS certificate/key pair is incomplete. Restore both files or deliberately rotate the certificate and update the Panel's trusted CA."
elif [[ "$UPDATE_MODE" != true && "$KEY_EXISTS" == false ]]; then
  mkdir -p "$(dirname "$KEY_FILE")" "$(dirname "$CERT_FILE")"
  use_public_cert=""
  if [[ "$SELF_SIGNED" == true ]]; then
    use_public_cert=""
  elif [[ -n "$CERT_SOURCE_PATH" && -n "$KEY_SOURCE_PATH" ]]; then
    use_public_cert=y
  elif [[ "$ASSUME_YES" != true ]]; then
    log "A self-signed certificate will be generated by default."
    read -r -p "Do you want to use your own public certificate instead? (Y/n): " use_public_cert
  fi
  if [[ "$use_public_cert" =~ ^[Yy]$ ]]; then
    if [[ -n "$CERT_SOURCE_PATH" ]]; then
      [[ -s "$CERT_SOURCE_PATH" ]] || fail "Certificate file not found: $CERT_SOURCE_PATH"
      cp "$CERT_SOURCE_PATH" "$CERT_FILE"
    else
      read -r -p "Please paste the content OR the path to the Client Certificate file: " cert_input
      if [[ -f "$cert_input" ]]; then
        cp "$cert_input" "$CERT_FILE"
      else
        printf '%s\n' "$cert_input" > "$CERT_FILE"
        while IFS= read -r cert_line; do
          [[ -z "$cert_line" ]] && break
          printf '%s\n' "$cert_line" >> "$CERT_FILE"
        done
      fi
    fi
    if [[ -n "$KEY_SOURCE_PATH" ]]; then
      [[ -s "$KEY_SOURCE_PATH" ]] || fail "Private key file not found: $KEY_SOURCE_PATH"
      cp "$KEY_SOURCE_PATH" "$KEY_FILE"
    else
      read -r -p "Please paste the content OR the path to the Private Key file: " key_input
      if [[ -f "$key_input" ]]; then
        cp "$key_input" "$KEY_FILE"
      else
        printf '%s\n' "$key_input" > "$KEY_FILE"
        while IFS= read -r key_line; do
          [[ -z "$key_line" ]] && break
          printf '%s\n' "$key_line" >> "$KEY_FILE"
        done
      fi
    fi
    openssl x509 -in "$CERT_FILE" -noout >/dev/null 2>&1 || fail "The supplied certificate is not a valid PEM X.509 certificate."
    CERT_PUBLIC_KEY="$(openssl x509 -in "$CERT_FILE" -pubkey -noout | openssl pkey -pubin -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"
    PRIVATE_PUBLIC_KEY="$(openssl pkey -in "$KEY_FILE" -pubout -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"
    [[ -n "$CERT_PUBLIC_KEY" && "$CERT_PUBLIC_KEY" == "$PRIVATE_PUBLIC_KEY" ]] || fail "The supplied certificate and private key do not match."
    if [[ "$PUBLIC_ADDRESS_SET" == true && "$PUBLIC_ADDRESS" != "127.0.0.1" ]]; then
      if [[ "$PUBLIC_ADDRESS" == *:* || "$PUBLIC_ADDRESS" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        openssl x509 -in "$CERT_FILE" -noout -checkip "$PUBLIC_ADDRESS" >/dev/null 2>&1 \
          || fail "Supplied certificate does not cover IP $PUBLIC_ADDRESS."
      else
        openssl x509 -in "$CERT_FILE" -noout -checkhost "$PUBLIC_ADDRESS" >/dev/null 2>&1 \
          || fail "Supplied certificate does not cover hostname $PUBLIC_ADDRESS."
      fi
    fi
    log "Public certificate and private key installed."
  else
    if [[ "$PUBLIC_ADDRESS" != "127.0.0.1" ]]; then
      if [[ "$PUBLIC_ADDRESS" == *:* || "$PUBLIC_ADDRESS" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        CERT_SAN+=",IP:$PUBLIC_ADDRESS"
      else
        CERT_SAN+=",DNS:$PUBLIC_ADDRESS"
      fi
    fi
    if [[ -n "$SAN_ENTRIES" ]]; then CERT_SAN+=",$SAN_ENTRIES"; fi
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
      -keyout "$KEY_FILE" -out "$CERT_FILE" \
      -days 3650 -nodes -subj "/CN=$PUBLIC_ADDRESS" -addext "subjectAltName=$CERT_SAN"
    log "Self-signed certificate successfully generated."
  fi
elif [[ "$KEY_EXISTS" == true ]]; then
  openssl x509 -in "$CERT_FILE" -noout -checkend 86400 >/dev/null 2>&1 \
    || fail "Existing Node TLS certificate is expired or expires within 24 hours. Renew it deliberately and update the Panel's trusted CA."
  CERT_PUBLIC_KEY="$(openssl x509 -in "$CERT_FILE" -pubkey -noout | openssl pkey -pubin -outform DER 2>/dev/null | sha256sum | awk '{print $1}')" \
    || fail "Could not read the public key from the existing Node certificate."
  PRIVATE_PUBLIC_KEY="$(openssl pkey -in "$KEY_FILE" -pubout -outform DER 2>/dev/null | sha256sum | awk '{print $1}')" \
    || fail "Could not read the public key from the existing Node private key."
  [[ -n "$CERT_PUBLIC_KEY" && "$CERT_PUBLIC_KEY" == "$PRIVATE_PUBLIC_KEY" ]] \
    || fail "Existing Node TLS certificate and private key do not match. Restore the matching pair."
  if [[ "$PUBLIC_ADDRESS_SET" == true && "$PUBLIC_ADDRESS" != "127.0.0.1" ]]; then
    if [[ "$PUBLIC_ADDRESS" == *:* || "$PUBLIC_ADDRESS" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
      openssl x509 -in "$CERT_FILE" -noout -checkip "$PUBLIC_ADDRESS" >/dev/null 2>&1 \
        || fail "Existing Node certificate does not cover IP $PUBLIC_ADDRESS. Renew it deliberately and update the Panel's trusted CA."
    else
      openssl x509 -in "$CERT_FILE" -noout -checkhost "$PUBLIC_ADDRESS" >/dev/null 2>&1 \
        || fail "Existing Node certificate does not cover hostname $PUBLIC_ADDRESS. Renew it deliberately and update the Panel's trusted CA."
    fi
  fi
fi

API_KEY="$(cat /proc/sys/kernel/random/uuid)"
if [[ -e "$ENV_FILE" ]]; then
  EXISTING_API_KEY="$(read_env_value API_KEY || true)"
  if [[ "$EXISTING_API_KEY" =~ ^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$ && "${EXISTING_API_KEY,,}" != "00000000-0000-0000-0000-000000000000" ]]; then
    API_KEY="$EXISTING_API_KEY"
  elif [[ "$UPDATE_MODE" == true ]]; then
    fail "Existing API_KEY is missing or malformed. Update cancelled to avoid breaking Panel-to-Node authentication; restore the known API key first."
  fi
  if [[ "$UPDATE_MODE" != true ]]; then
    BACKUP="$ENV_FILE.backup.$(date -u +%Y%m%d%H%M%S)"
    cp -a "$ENV_FILE" "$BACKUP"
    warn "Existing Node environment backed up to $BACKUP."
  fi
fi
if [[ "$API_KEY_SET" == true ]]; then
  API_KEY="$API_KEY_INPUT"
elif [[ "$UPDATE_MODE" != true && "$ASSUME_YES" != true ]]; then
  if [[ -n "${EXISTING_API_KEY:-}" && "$EXISTING_API_KEY" =~ ^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$ ]]; then
    read -r -p "Enter your API Key (leave blank to keep the existing key, or enter a new UUID): " entered_api_key
  else
    read -r -p "Enter your API Key (must be a valid UUID (any version), leave blank to auto-generate): " entered_api_key
  fi
  [[ -z "$entered_api_key" ]] || API_KEY="$entered_api_key"
  if [[ -z "$entered_api_key" && -z "${EXISTING_API_KEY:-}" ]]; then
    log "No API Key provided. A random UUID version 4 has been generated."
  fi
fi
[[ "$API_KEY" =~ ^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$ && "${API_KEY,,}" != "00000000-0000-0000-0000-000000000000" ]] || fail "API Key must be a valid non-zero UUID."


# Keep the original PasarGuard Node installer choices, adapted to the
# standalone Pro runtime and its dedicated MTProto management endpoint.
if [[ -f "$ENV_FILE" && "$SERVICE_PROTOCOL_SET" != true ]]; then
  EXISTING_PROTOCOL="$(read_env_value SERVICE_PROTOCOL || true)"
  [[ "$EXISTING_PROTOCOL" == "rest" ]] && SERVICE_PROTOCOL=rest || SERVICE_PROTOCOL=grpc
fi
if [[ "$UPDATE_MODE" != true && "$SERVICE_PROTOCOL_SET" != true && "$ASSUME_YES" != true ]]; then
  read -r -p "GRPC is recommended by default. Do you want to use REST protocol instead? (y/N): " use_rest
  [[ "$use_rest" =~ ^[Yy]$ ]] && SERVICE_PROTOCOL=rest || SERVICE_PROTOCOL=grpc
fi

get_occupied_ports() {
  ss -H -lntu 2>/dev/null | awk '{print $5}' | sed -E 's/.*:([0-9]+)$/\1/' | sort -u
}
is_port_occupied() { grep -qx "$1" <<<"$OCCUPIED_PORTS"; }
OCCUPIED_PORTS="$(get_occupied_ports)"

# A port occupied by this already-running Node installation is reusable during
# an interactive override/update. Any other occupied port must be rejected.
port_is_available() {
  local candidate="$1"
  [[ "$candidate" =~ ^[0-9]+$ ]] && (( candidate >= 1 && candidate <= 65535 )) || return 1
  if [[ "$UPDATE_MODE" == true ]]; then return 0; fi
  if is_port_occupied "$candidate"; then
    if systemctl is-active --quiet "${APP_NAME}.service" \
      && { [[ "$candidate" == "$EXISTING_SERVICE_PORT" ]] || [[ "$candidate" == "$EXISTING_API_PORT" ]]; }; then
      return 0
    fi
    return 1
  fi
  return 0
}

SERVICE_PORT_DEFAULT="$SERVICE_PORT"
if [[ "$UPDATE_MODE" != true && "$SERVICE_PORT_SET" != true && "$ASSUME_YES" != true ]]; then
  while true; do
    if [[ "$SERVICE_PORT" == "$API_PORT" ]]; then
      warn "SERVICE_PORT and API_PORT must be different."
      SERVICE_PORT=""
    fi
    if [[ -z "$SERVICE_PORT" ]]; then
      read -r -p "Enter the SERVICE_PORT (default ${SERVICE_PORT_DEFAULT}): " entered_port
      SERVICE_PORT="${entered_port:-$SERVICE_PORT_DEFAULT}"
    fi
    [[ "$SERVICE_PORT" =~ ^[0-9]+$ ]] && (( SERVICE_PORT >= 1 && SERVICE_PORT <= 65535 )) || {
      warn "Invalid port. Please enter a port between 1 and 65535."
      SERVICE_PORT=""
      continue
    }
    if [[ "$SERVICE_PORT" == "$API_PORT" ]] || ! port_is_available "$SERVICE_PORT"; then
      warn "Port $SERVICE_PORT is already in use or conflicts with the MTProto API port. Please enter another port."
      SERVICE_PORT=""
      continue
    fi
    SERVICE_PORT_SET=true
    break
  done
fi

API_PORT_DEFAULT="$API_PORT"
if [[ "$UPDATE_MODE" != true && "$API_PORT_SET" != true && "$ASSUME_YES" != true ]]; then
  while true; do
    read -r -p "Enter the API_PORT for MTProto management (default ${API_PORT_DEFAULT}): " entered_api_port
    API_PORT="${entered_api_port:-$API_PORT_DEFAULT}"
    [[ "$API_PORT" =~ ^[0-9]+$ ]] && (( API_PORT >= 1 && API_PORT <= 65535 )) || {
      warn "Invalid port. Please enter a port between 1 and 65535."
      continue
    }
    if [[ "$API_PORT" == "$SERVICE_PORT" ]]; then
      warn "API_PORT and SERVICE_PORT must be different. Please enter another port."
      continue
    fi
    if ! port_is_available "$API_PORT"; then
      warn "Port $API_PORT is already in use. Please enter another port."
      continue
    fi
    API_PORT_SET=true
    break
  done
fi

[[ "$SERVICE_PORT" =~ ^[0-9]+$ ]] && (( SERVICE_PORT >= 1 && SERVICE_PORT <= 65535 )) || fail "Invalid SERVICE_PORT: $SERVICE_PORT"
[[ "$API_PORT" =~ ^[0-9]+$ ]] && (( API_PORT >= 1 && API_PORT <= 65535 )) || fail "Invalid API_PORT: $API_PORT"
(( SERVICE_PORT != API_PORT )) || fail "SERVICE_PORT and API_PORT must be different."
if [[ "$UPDATE_MODE" != true ]]; then
  if ! port_is_available "$SERVICE_PORT"; then
    fail "Node service port $SERVICE_PORT is already in use. Choose another port."
  fi
  if ! port_is_available "$API_PORT"; then
    fail "MTProto API port $API_PORT is already in use. Choose another port."
  fi
fi

log "Selected ports:  $SERVICE_PORT/tcp (Node) and $API_PORT/tcp (MTProto API)"
log "Preparing a dedicated, executable Go toolchain and downloading locked modules..."
cd "$SOURCE_DIR"

# Do not trust a pre-existing GOPROXY setting from the shell: it may point only
# to proxy.golang.org, which is unreachable on some VPS regions. IDONT_GOPROXY
# remains available as an explicit administrator override.
export GOPROXY="${IDONT_GOPROXY:-https://goproxy.cn|https://proxy.golang.org|direct}"
export GOSUMDB="${GOSUMDB:-sum.golang.org}"
export GOMODCACHE="${IDONT_GOMODCACHE:-/var/cache/idont-node/go-mod}"
export GOCACHE="${IDONT_GOCACHE:-/var/cache/idont-node/go-build}"
install -d -m 0755 "$GOMODCACHE" "$GOCACHE"
log "Using Go module proxy chain: $GOPROXY"

GO_REQUIRED_VERSION="$(awk '$1 == "go" { print $2; exit }' "$SOURCE_DIR/go.mod")"
[[ "$GO_REQUIRED_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "Could not read a supported Go version from go.mod."
GO_BOOTSTRAP_BIN=""
for go_candidate in /usr/bin/go /usr/local/go/bin/go "$(command -v go || true)"; do
  if [[ -n "$go_candidate" && -x "$go_candidate" ]] && env -u GOROOT GOTOOLCHAIN=local "$go_candidate" version >/dev/null 2>&1; then
    GO_BOOTSTRAP_BIN="$go_candidate"
    break
  fi
done
[[ -n "$GO_BOOTSTRAP_BIN" ]] || fail "A working bootstrap Go installation is required to download Go ${GO_REQUIRED_VERSION}."
case "$GOARCH" in
  amd64|arm64) GO_TOOLCHAIN_PLATFORM="linux-${GOARCH}" ;;
  *) fail "Unsupported Go toolchain architecture: $GOARCH" ;;
esac
GO_TOOLCHAIN_MODULE_VERSION="v0.0.1-go${GO_REQUIRED_VERSION}.${GO_TOOLCHAIN_PLATFORM}"
GO_TOOLCHAIN_CACHE="$GOMODCACHE/golang.org/toolchain@${GO_TOOLCHAIN_MODULE_VERSION}"
if [[ ! -f "$GO_TOOLCHAIN_CACHE/bin/go" || ! -f "$GO_TOOLCHAIN_CACHE/pkg/tool/linux_${GOARCH}/compile" ]]; then
  log "Downloading the official Go ${GO_REQUIRED_VERSION} toolchain through the configured proxy chain..."
  GO_BOOTSTRAP_DIR="$(mktemp -d /tmp/idont-node-go-bootstrap.XXXXXX)"
  if ! (
    cd "$GO_BOOTSTRAP_DIR"
    env -u GOROOT GOTOOLCHAIN=local GO111MODULE=on "$GO_BOOTSTRAP_BIN" mod init example.com/idont-node-toolchain-bootstrap >/dev/null
    downloaded=false
    for attempt in 1 2 3; do
      if env -u GOROOT GOTOOLCHAIN=local GO111MODULE=on "$GO_BOOTSTRAP_BIN" mod download "golang.org/toolchain@${GO_TOOLCHAIN_MODULE_VERSION}"; then
        downloaded=true
        break
      fi
      warn "Go toolchain download attempt $attempt/3 failed."
      sleep 2
    done
    [[ "$downloaded" == true ]]
  ); then
    rm -rf -- "$GO_BOOTSTRAP_DIR"
    fail "Could not download Go ${GO_REQUIRED_VERSION}. Check network access and the configured Go proxies."
  fi
  rm -rf -- "$GO_BOOTSTRAP_DIR"
fi
[[ -f "$GO_TOOLCHAIN_CACHE/bin/go" && -f "$GO_TOOLCHAIN_CACHE/pkg/tool/linux_${GOARCH}/compile" ]] || fail "The downloaded Go ${GO_REQUIRED_VERSION} toolchain is incomplete."

# Go's module cache can live on a noexec mount or contain compiler files without
# execute bits. Copy the toolchain to a system executable path, restore modes,
# and test the compiler before using it. /opt is a fallback if /usr/local is noexec.
GO_TOOLCHAIN_ROOT_NAME="go${GO_REQUIRED_VERSION}-linux-${GOARCH}"
GO_TOOLCHAIN_ROOT=""
for candidate in "/usr/local/lib/idont-node/toolchains/${GO_TOOLCHAIN_ROOT_NAME}" "/opt/idont-node/toolchains/${GO_TOOLCHAIN_ROOT_NAME}"; do
  candidate_parent="$(dirname "$candidate")"
  install -d -m 0755 "$candidate_parent" || continue
  if [[ -L "$candidate" ]]; then
    warn "Refusing symlinked Go toolchain path: $candidate"
    continue
  fi
  if [[ -f "$candidate/bin/go" && -f "$candidate/pkg/tool/linux_${GOARCH}/compile" ]]; then
    chmod 0755 "$candidate/bin/go" 2>/dev/null || true
    [[ ! -f "$candidate/bin/gofmt" ]] || chmod 0755 "$candidate/bin/gofmt" 2>/dev/null || true
    find "$candidate/pkg/tool/linux_${GOARCH}" -maxdepth 1 -type f -exec chmod 0755 {} + 2>/dev/null || true
    if env -u GOROOT "$candidate/bin/go" tool compile -V=full >/dev/null 2>&1; then
      GO_TOOLCHAIN_ROOT="$candidate"
      break
    fi
  fi
  GO_TOOLCHAIN_STAGE="$(mktemp -d "$candidate_parent/.idont-go-stage.XXXXXX")" || continue
  cp -a "$GO_TOOLCHAIN_CACHE/." "$GO_TOOLCHAIN_STAGE/"
  chmod 0755 "$GO_TOOLCHAIN_STAGE/bin/go"
  [[ ! -f "$GO_TOOLCHAIN_STAGE/bin/gofmt" ]] || chmod 0755 "$GO_TOOLCHAIN_STAGE/bin/gofmt"
  find "$GO_TOOLCHAIN_STAGE/pkg/tool/linux_${GOARCH}" -maxdepth 1 -type f -exec chmod 0755 {} +
  if env -u GOROOT "$GO_TOOLCHAIN_STAGE/bin/go" tool compile -V=full >/dev/null 2>&1; then
    if [[ -e "$candidate" ]]; then
      mv "$candidate" "${candidate}.previous.$(date -u +%Y%m%d%H%M%S)"
    fi
    mv "$GO_TOOLCHAIN_STAGE" "$candidate"
    GO_TOOLCHAIN_ROOT="$candidate"
    break
  fi
  rm -rf -- "$GO_TOOLCHAIN_STAGE"
done
[[ -n "$GO_TOOLCHAIN_ROOT" ]] || {
  MOUNT_INFO="$(findmnt -no TARGET,OPTIONS -T /usr/local/lib 2>/dev/null || true)"
  fail "Go compiler is still not executable after permission repair. Check noexec mounts (for example: $MOUNT_INFO)."
}
export GOROOT="$GO_TOOLCHAIN_ROOT"
export PATH="$GOROOT/bin:$PATH"
export GOTOOLCHAIN=local
GO_VERSION="$(go env GOVERSION)"
[[ "$GO_VERSION" == "go${GO_REQUIRED_VERSION}" ]] || fail "Wrong Go toolchain selected: $GO_VERSION (required go${GO_REQUIRED_VERSION})."
go tool compile -V=full >/dev/null || fail "Go compiler preflight failed; refusing to continue installation."
log "Verified executable toolchain: $GO_VERSION ($GOROOT)"

GO_MODULES_READY=false
for attempt in 1 2 3; do
  if go mod download; then GO_MODULES_READY=true; break; fi
  warn "Go dependency download attempt $attempt/3 failed."
  sleep 2
done
[[ "$GO_MODULES_READY" == true ]] || fail "Go dependency download failed after three attempts."

# Compile before installing Xray/MTG, creating users, replacing source snapshots,
# or changing the systemd unit. A compiler failure therefore leaves services alone.
BUILD_STAGE_DIR="$(mktemp -d /var/tmp/idont-node-build.XXXXXX)"
log "Prebuilding IDONT-NODE before making system changes..."
(
  cd "$SOURCE_DIR"
  CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -ldflags='-s -w -buildid=' -o "$BUILD_STAGE_DIR/pasarguard-node" ./cmd/node
)
[[ -s "$BUILD_STAGE_DIR/pasarguard-node" ]] || fail "Go build completed without producing the Node binary."
chmod 0755 "$BUILD_STAGE_DIR/pasarguard-node"
log "Node binary build preflight succeeded."

if [[ "$UPDATE_MODE" != true ]]; then
  log "Installing Xray and checksum-pinned GeoIP/GeoSite assets..."
  # Resolve the Xray installer URL from the Makefile without assuming one
  # specific Make assignment operator or whitespace style. Some source archives
  # omit this variable entirely, so retain the known, commit-pinned compatible
  # installer URL as a safe fallback. Administrators may override it explicitly.
  XRAY_INSTALLER_URL="${NODE_XRAY_INSTALLER_URL:-$(awk '
    /^[[:space:]]*(export[[:space:]]+)?XRAY_INSTALLER_URL[[:space:]]*([?:+]?=)/ {
      line=$0
      sub(/^[[:space:]]*(export[[:space:]]+)?XRAY_INSTALLER_URL[[:space:]]*/, "", line)
      sub(/^[^=]*=[[:space:]]*/, "", line)
      sub(/[[:space:]]*#.*/, "", line)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", line)
      sub(/\r$/, "", line)
      if (line ~ /^https:\/\/[^[:space:]]+$/) { print line; exit }
    }
  ' "$SOURCE_DIR/Makefile" 2>/dev/null || true)}"
  if [[ -z "$XRAY_INSTALLER_URL" ]]; then
    XRAY_INSTALLER_URL="https://github.com/PasarGuard/scripts/raw/1fce1b19aaa54449ec0abdc4098b49027a170705/install_core.sh"
    warn "XRAY_INSTALLER_URL is absent from the Makefile; using the pinned compatibility installer."
  fi
  [[ "$XRAY_INSTALLER_URL" == https://* ]] || fail "XRAY_INSTALLER_URL must use HTTPS."
  log "Using pinned Xray release: $XRAY_TAG"
  case "$GOARCH" in amd64) XRAY_ARCH=64 ;; arm64) XRAY_ARCH=arm64-v8a ;; esac
  XRAY_INSTALLER="$(mktemp)"
  curl -fsSL --retry 3 --retry-delay 2 "$XRAY_INSTALLER_URL" -o "$XRAY_INSTALLER"
  bash "$XRAY_INSTALLER" --tag "$XRAY_TAG" --os linux --arch "$XRAY_ARCH"
  rm -f "$XRAY_INSTALLER"
  XRAY_INSTALLER=""
  [[ -x /usr/local/bin/xray ]] || fail "Xray binary was not installed."
  # Install and validate GeoIP/GeoSite directly. This intentionally avoids
  # `make install_geofiles`, which may not exist in the version-tagged source
  # archive selected by the bootstrap installer.
  install_xray_geofiles
  [[ -s /usr/local/share/xray/geoip.dat ]] || fail "Xray GeoIP asset is missing or empty after installation."
  [[ -s /usr/local/share/xray/geosite.dat ]] || fail "Xray GeoSite asset is missing or empty after installation."
  log "Installing MTG sidecar binary..."
  GOBIN=/usr/local/bin go install github.com/9seconds/mtg/v2@v2.3.0
  [[ -x /usr/local/bin/mtg ]] || fail "MTG installation failed."
else
  log "Node update mode: keeping installed Xray, GeoIP/GeoSite, MTG and firewall policy unchanged."
fi

if ! getent group "$APP_GROUP" >/dev/null; then groupadd --system "$APP_GROUP"; fi
if ! id "$APP_USER" >/dev/null 2>&1; then useradd --system --gid "$APP_GROUP" --home-dir "$APP_ROOT" --shell /usr/sbin/nologin "$APP_USER"; fi
[[ "$(realpath -m "$GENERATED_CONFIG_PATH")" == "$(realpath -m "$DATA_DIR/generated")" ]] || fail "GENERATED_CONFIG_PATH must be $DATA_DIR/generated/"
install -d -o root -g "$APP_GROUP" -m 0750 "$APP_ROOT" "$APP_ROOT/releases" "$DATA_DIR" "$DATA_DIR/certs" "$CONFIG_DIR"
install -d -o "$APP_USER" -g "$APP_GROUP" -m 0750 "$DATA_DIR/generated" "$DATA_DIR/logs"
# Keep a root-owned copy of the exact source used for this installation. The
# Panel's maintenance API can then schedule update.sh without depending on the
# administrator's temporary ZIP extraction directory.
SOURCE_STORE="$APP_ROOT/source"
if [[ "$(realpath -m "$SOURCE_DIR")" != "$(realpath -m "$SOURCE_STORE")" ]]; then
  SOURCE_STAGE="$APP_ROOT/.source-stage.$$"
  rm -rf -- "$SOURCE_STAGE"
  install -d -m 0755 "$SOURCE_STAGE"
  cp -a "$SOURCE_DIR/." "$SOURCE_STAGE/"
  rm -rf -- "$SOURCE_STAGE/.git" "$SOURCE_STAGE/.pytest_cache"
  find "$SOURCE_STAGE" -type d -name __pycache__ -prune -exec rm -rf {} +
  rm -rf -- "$APP_ROOT/source.previous"
  if [[ -d "$SOURCE_STORE" ]]; then mv "$SOURCE_STORE" "$APP_ROOT/source.previous"; fi
  mv "$SOURCE_STAGE" "$SOURCE_STORE"
  chown -R root:root "$SOURCE_STORE"
  chmod -R go-w "$SOURCE_STORE"
fi

# Expose instance-scoped maintenance commands to this Node process only.
# Helpers are root-owned and fixed to this instance; no request-controlled paths are accepted.
cat > "$UPDATE_HELPER" <<WRAPPER
#!/usr/bin/env bash
set -Eeuo pipefail
APP_ROOT=$(printf '%q' "$APP_ROOT")
NODE_NAME=$(printf '%q' "$NODE_NAME")
SOURCE_STORE="\$APP_ROOT/source"
[[ -x "\$SOURCE_STORE/update.sh" ]] || { echo "Installed IDONT-NODE updater source is missing" >&2; exit 1; }
exec systemd-run --quiet --collect --unit=idont-node-update-\$(date +%s) --property=Type=oneshot --setenv=HOME=/root /bin/bash "\$SOURCE_STORE/update.sh" --name "\$NODE_NAME"
WRAPPER
cat > "$CORE_HELPER" <<CORE_WRAPPER
#!/usr/bin/env bash
set -Eeuo pipefail
NODE_SERVICE=$(printf '%q' "$APP_NAME")
VERSION="\$(python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("core_version", "latest"))')"
[[ "\$VERSION" == latest || "\$VERSION" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid Xray core version" >&2; exit 2; }
case "\$(uname -m)" in x86_64) ARCH=64 ;; aarch64|arm64) ARCH=arm64-v8a ;; *) echo "Unsupported architecture" >&2; exit 2 ;; esac
exec systemd-run --quiet --collect --unit=idont-node-core-update-\$(date +%s) /usr/local/libexec/idont-node-core-update-worker "\$VERSION" "\$ARCH" "\$NODE_SERVICE"
CORE_WRAPPER
install -d -m 0755 /usr/local/libexec
cat > /usr/local/libexec/idont-node-core-update-worker <<'CORE_WORKER'
#!/usr/bin/env bash
set -Eeuo pipefail
VERSION="${1:?missing Xray version}"
ARCH="${2:?missing Xray architecture}"
NODE_SERVICE="${3:?missing Node service}"
[[ "$NODE_SERVICE" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,63}$ ]] || exit 2
[[ "$VERSION" == latest || "$VERSION" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
curl -fsSL --retry 3 --retry-delay 2 "https://github.com/PasarGuard/scripts/raw/1fce1b19aaa54449ec0abdc4098b49027a170705/install_core.sh" -o "$tmp"
bash "$tmp" --tag "$VERSION" --os linux --arch "$ARCH"
systemctl restart "$NODE_SERVICE"
CORE_WORKER
cat > "$RESET_HELPER" <<RESET_WRAPPER
#!/usr/bin/env bash
set -Eeuo pipefail
exec systemd-run --quiet --collect --unit=idont-node-hard-reset-\$(date +%s) /bin/systemctl restart $(printf '%q' "$APP_NAME")
RESET_WRAPPER
chmod 0755 "$UPDATE_HELPER" "$CORE_HELPER" "$RESET_HELPER" /usr/local/libexec/idont-node-core-update-worker
chown root:root "$UPDATE_HELPER" "$CORE_HELPER" "$RESET_HELPER" /usr/local/libexec/idont-node-core-update-worker
install -d -m 0755 /etc/sudoers.d
printf '%s\n' \
  "$APP_USER ALL=(root) NOPASSWD: $UPDATE_HELPER" \
  "$APP_USER ALL=(root) NOPASSWD: $CORE_HELPER" \
  "$APP_USER ALL=(root) NOPASSWD: $RESET_HELPER" \
  > "$SUDOERS_FILE"
chmod 0440 "$SUDOERS_FILE"
# A single safe dispatcher supports: sudo update <instance-name>.
cat > /usr/local/bin/update <<'UPDATE_DISPATCHER'
#!/usr/bin/env bash
set -Eeuo pipefail
if [[ "$EUID" -ne 0 ]]; then echo "Run as root: sudo update <instance-name>" >&2; exit 1; fi
NAME="${1:-}"
[[ "$NAME" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,29}$ ]] || { echo "Usage: sudo update <instance-name>" >&2; exit 2; }
shift
SOURCE="/opt/$NAME/source/update.sh"
[[ -x "$SOURCE" ]] || { echo "IDONT-NODE instance '$NAME' was not found at /opt/$NAME" >&2; exit 1; }
exec /bin/bash "$SOURCE" --name "$NAME" "$@"
UPDATE_DISPATCHER
chmod 0755 /usr/local/bin/update
chown root:root /usr/local/bin/update
if command -v visudo >/dev/null 2>&1; then visudo -cf "$SUDOERS_FILE" >/dev/null || fail "Invalid Node maintenance sudoers rules."; fi
CERT_DIR_REAL="$(realpath -m "$DATA_DIR/certs")"
if [[ "$(realpath -m "$KEY_FILE")" == "$CERT_DIR_REAL"/* && "$(realpath -m "$CERT_FILE")" == "$CERT_DIR_REAL"/* ]]; then
  chown root:"$APP_GROUP" "$KEY_FILE" "$CERT_FILE"
  chmod 0640 "$KEY_FILE"
  chmod 0644 "$CERT_FILE"
else
  warn "TLS files are outside $DATA_DIR/certs; their ownership was left unchanged. $APP_USER must be able to read them."
fi
[[ -e "$ENV_FILE" ]] || install -m 0640 -o root -g "$APP_GROUP" /dev/null "$ENV_FILE"
RELEASE_ID="${VERSION}-$(date -u +%Y%m%d%H%M%S)"
RELEASE_DIR="$APP_ROOT/releases/$RELEASE_ID"
install -d -o root -g "$APP_GROUP" -m 0750 "$RELEASE_DIR" "$RELEASE_DIR/bin"
log "Installing the prebuilt and verified Node binary..."
install -m 0755 -o root -g "$APP_GROUP" "$BUILD_STAGE_DIR/pasarguard-node" "$RELEASE_DIR/bin/pasarguard-node"
chown -R root:"$APP_GROUP" "$RELEASE_DIR"
rm -rf -- "$BUILD_STAGE_DIR"
BUILD_STAGE_DIR=""


set_env_value(){  local key="$1" value="$2" force="${3:-false}"
  if grep -qE "^[[:space:]]*${key}[[:space:]]*=" "$ENV_FILE"; then
    if [[ "$force" == true ]]; then sed -i -E "s|^[[:space:]]*${key}[[:space:]]*=.*|${key}=${value}|" "$ENV_FILE"; fi
  else
    printf '%s=%s\n' "$key" "$value" >> "$ENV_FILE"
  fi
}
set_env_value SERVICE_PORT "$SERVICE_PORT" "$SERVICE_PORT_SET"
set_env_value API_PORT "$API_PORT" "$API_PORT_SET"
set_env_value NODE_HOST "$NODE_HOST" "$NODE_HOST_SET"
set_env_value NODE_LISTEN_ADDRESSES "$NODE_LISTEN_ADDRESSES" true
set_env_value SERVICE_PROTOCOL "$SERVICE_PROTOCOL" true
set_env_value API_KEY "$API_KEY" true
set_env_value SSL_CERT_FILE "$CERT_FILE"
set_env_value SSL_KEY_FILE "$KEY_FILE"
set_env_value XRAY_EXECUTABLE_PATH /usr/local/bin/xray
set_env_value XRAY_ASSETS_PATH /usr/local/share/xray
set_env_value MTG_EXECUTABLE_PATH /usr/local/bin/mtg
set_env_value GENERATED_CONFIG_PATH "$GENERATED_CONFIG_PATH"
set_env_value PG_NODE_WG_HOST_ROUTING 1
chown root:"$APP_GROUP" "$ENV_FILE"
chmod 0640 "$ENV_FILE"

ln -sfn "$RELEASE_DIR" "$APP_ROOT/current.new"
mv -Tf "$APP_ROOT/current.new" "$APP_ROOT/current"
chown -h root:"$APP_GROUP" "$APP_ROOT/current"
UNIT_FILE="/etc/systemd/system/${APP_NAME}.service"
cat > "$UNIT_FILE" <<UNITFILE
[Unit]
Description=IDONT-NODE ${NODE_NAME} ${VERSION}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${APP_USER}
Group=${APP_GROUP}
WorkingDirectory=${CONFIG_DIR}
Environment=PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
Environment=HOME=${DATA_DIR}
Environment=NODE_INSTANCE_NAME=${NODE_NAME}
Environment=NODE_UPDATE_HELPER=${UPDATE_HELPER}
ExecStart=${APP_ROOT}/current/bin/pasarguard-node
Restart=on-failure
RestartSec=3
StartLimitIntervalSec=0
TimeoutStartSec=90
TimeoutStopSec=25
KillSignal=SIGTERM
UMask=0077
LimitNOFILE=1048576
TasksMax=4096
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW CAP_SETUID CAP_SETGID CAP_AUDIT_WRITE
# Sudo is restricted to the fixed updater launcher by ${SUDOERS_FILE}.
# Keep setuid available so that narrowly scoped maintenance action can elevate.
NoNewPrivileges=false
ProtectSystem=full
ProtectHome=true
PrivateTmp=true
ReadWritePaths=${DATA_DIR}/generated ${DATA_DIR}/logs

[Install]
WantedBy=multi-user.target
UNITFILE
chmod 0644 "$UNIT_FILE"
systemctl daemon-reload
if [[ "$UPDATE_MODE" == true ]]; then
  log "Update mode: firewall rules left unchanged."
elif command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active' && [[ -n "$PANEL_ADDRESS" ]]; then
  for port in "$SERVICE_PORT" "$API_PORT"; do
    ufw insert 1 deny "${port}/tcp" >/dev/null
    ufw insert 1 allow from "$PANEL_ADDRESS" to any port "$port" proto tcp >/dev/null
  done
  log "UFW restricted Node ports to trusted Panel address: $PANEL_ADDRESS"
else
  warn "If a firewall is enabled (e.g. UFW or provider firewall), allow ${SERVICE_PORT}/tcp and ${API_PORT}/tcp so the Panel can reach this Node."
  if [[ -n "$PANEL_ADDRESS" ]]; then
    warn "--panel-address was supplied, but UFW is not active. Apply the allow-list in your provider firewall."
  fi
fi
# Node instances are always enabled at boot and started immediately.
systemctl enable "${APP_NAME}.service"
if systemctl is-active --quiet "${APP_NAME}.service"; then
  systemctl restart "${APP_NAME}.service"
else
  systemctl start "${APP_NAME}.service"
fi
NODE_HEALTHY=false
for _ in {1..20}; do
  if systemctl is-active --quiet "${APP_NAME}.service" \
    && ss -lntH | awk '{print $4}' | grep -Eq "[:.]${SERVICE_PORT}$" \
    && ss -lntH | awk '{print $4}' | grep -Eq "[:.]${API_PORT}$"; then
    NODE_HEALTHY=true
    break
  fi
  sleep 1
done
if [[ "$NODE_HEALTHY" != true ]]; then
  journalctl -u "${APP_NAME}.service" -n 100 --no-pager || true
  fail "Node failed its systemd/listening-port health check. Inspect: journalctl -u ${APP_NAME} -n 200"
fi

cat <<RESULT

============================================================
✓ Node installation completed for version: ${VERSION}
============================================================
 node is set up with the following IP: ${PUBLIC_ADDRESS} and Port: ${SERVICE_PORT}.
Service:       systemctl status ${APP_NAME}
Logs:          journalctl -u ${APP_NAME} -f
Config:        ${ENV_FILE}
Persistent:    ${DATA_DIR}
Install root:  ${APP_ROOT}
MTProto API:   ${NODE_LISTEN_ADDRESSES} (port ${API_PORT}/tcp)
Please use the following Certificate in PasarGuard Panel (it's located in ${DATA_DIR}/certs):
RESULT
cat "$CERT_FILE"
cat <<RESULT

============================================================
Next, use the API Key (UUID v4) in PasarGuard Panel:
${API_KEY}
============================================================
RESULT
