#!/usr/bin/env bash
set -Eeuo pipefail
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
ORIGINAL_ARGS=("$@")
NODE_NAME="itp-node"
EXTRA_ARGS=()
while (($#)); do
  case "$1" in
    --name) [[ $# -ge 2 ]] || { echo "--name requires a value" >&2; exit 2; }; NODE_NAME="$2"; shift 2 ;;
    -h|--help) echo "Usage: sudo update <instance-name>  (or: sudo bash update.sh --name <instance-name>)"; exit 0 ;;
    *) EXTRA_ARGS+=("$1"); shift ;;
  esac
done
[[ "$NODE_NAME" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,47}$ ]] || { echo "Invalid Node instance name" >&2; exit 2; }
APP_ROOT="${NODE_APP_ROOT:-/opt/$NODE_NAME}"
CONFIG_DIR="${NODE_CONFIG_DIR:-/etc/$NODE_NAME}"
DATA_DIR="${NODE_DATA_DIR:-/var/lib/$NODE_NAME}"
SERVICE="$NODE_NAME"
BACKUP_ROOT="/var/backups/idont-node/$NODE_NAME"
LOCK_FILE="/run/lock/idont-node-$NODE_NAME-update.lock"
log(){ printf '\033[1;34m[IDONT-NODE %s Update]\033[0m %s\n' "$NODE_NAME" "$*"; }
fail(){ printf '\033[1;31m[ERROR]\033[0m %s\n' "$*" >&2; exit 1; }
if [[ "$EUID" -ne 0 ]]; then
  command -v sudo >/dev/null 2>&1 || fail "Root privileges required; run with sudo."
  exec sudo -E bash "$0" --name "$NODE_NAME" "${EXTRA_ARGS[@]}"
fi
command -v flock >/dev/null 2>&1 || fail "flock is required."
install -d -m 0755 /run/lock
exec 9>"$LOCK_FILE"
flock -n 9 || fail "An update for $NODE_NAME is already running."
[[ -f "$SCRIPT_DIR/install.sh" && -f "$SCRIPT_DIR/go.mod" && -f "$SCRIPT_DIR/controller/controller.go" ]] || fail "Complete IDONT-NODE source tree is required."
[[ -s "$CONFIG_DIR/.env" && -L "$APP_ROOT/current" && -x "$APP_ROOT/current/bin/pasarguard-node" ]] || fail "Instance $NODE_NAME is not installed or its configuration/release is missing."
[[ -f "/etc/systemd/system/$SERVICE.service" ]] || fail "systemd service $SERVICE is not installed."
command -v systemctl >/dev/null 2>&1 || fail "systemd is required."
command -v go >/dev/null 2>&1 || fail "Go is required to build the Node update."
OLD_TARGET="$(readlink -f "$APP_ROOT/current")"
[[ "$OLD_TARGET" == "$APP_ROOT/releases/"* && -x "$OLD_TARGET/bin/pasarguard-node" ]] || fail "Current release target is outside the managed instance release directory."
install -d -m 0700 "$BACKUP_ROOT"
BACKUP_DIR="$BACKUP_ROOT/update-$(date -u +%Y%m%dT%H%M%SZ)-$$"
install -d -m 0700 "$BACKUP_DIR"
cp -a "$CONFIG_DIR/.env" "$BACKUP_DIR/node.env"
cp -a "/etc/systemd/system/$SERVICE.service" "$BACKUP_DIR/$SERVICE.service"
if [[ -d "$APP_ROOT/source" ]]; then cp -a "$APP_ROOT/source" "$BACKUP_DIR/source"; fi
printf '%s\n' "$OLD_TARGET" > "$BACKUP_DIR/previous-release"
chmod 0600 "$BACKUP_DIR/previous-release"
TARGET_VERSION="$(tr -d '\r\n' < "$SCRIPT_DIR/PASARGUARDPRO_NODE_RELEASE" 2>/dev/null || true)"
log "Updating only instance $NODE_NAME (version ${TARGET_VERSION:-unknown})."
log "Per-instance backup: $BACKUP_DIR"
rollback(){
  local reason="$1"
  log "Update failed: $reason; restoring $NODE_NAME only."
  ln -sfn "$OLD_TARGET" "$APP_ROOT/current.rollback"
  mv -Tf "$APP_ROOT/current.rollback" "$APP_ROOT/current"
  cp -a "$BACKUP_DIR/node.env" "$CONFIG_DIR/.env"
  cp -a "$BACKUP_DIR/$SERVICE.service" "/etc/systemd/system/$SERVICE.service"
  if [[ -d "$BACKUP_DIR/source" ]]; then rm -rf "$APP_ROOT/source.rollback"; cp -a "$BACKUP_DIR/source" "$APP_ROOT/source.rollback"; rm -rf "$APP_ROOT/source"; mv "$APP_ROOT/source.rollback" "$APP_ROOT/source"; fi
  systemctl daemon-reload || true
  systemctl restart "$SERVICE" || true
  systemctl is-active --quiet "$SERVICE" || { journalctl -u "$SERVICE" -n 100 --no-pager || true; fail "Rollback failed; previous release retained at $OLD_TARGET"; }
  fail "Update rolled back. Backup retained at $BACKUP_DIR."
}
# --name is passed explicitly so install.sh resolves the same isolated paths.
if ! bash "$SCRIPT_DIR/install.sh" --name "$NODE_NAME" --update --yes "${EXTRA_ARGS[@]}"; then rollback "build/activation step failed"; fi
if ! systemctl restart "$SERVICE"; then rollback "systemd restart failed"; fi
SERVICE_PORT="$(sed -nE 's/^[[:space:]]*SERVICE_PORT[[:space:]]*=[[:space:]]*([^#]+).*$/\1/p' "$CONFIG_DIR/.env" | tail -n1 | tr -d "\"'[:space:]")"
API_PORT="$(sed -nE 's/^[[:space:]]*API_PORT[[:space:]]*=[[:space:]]*([^#]+).*$/\1/p' "$CONFIG_DIR/.env" | tail -n1 | tr -d "\"'[:space:]")"
SERVICE_PORT="${SERVICE_PORT:-62050}"; API_PORT="${API_PORT:-62051}"
healthy=false
for _ in {1..30}; do
  if systemctl is-active --quiet "$SERVICE" && ss -lntH | awk '{print $4}' | grep -Eq "[:.]${SERVICE_PORT}$" && ss -lntH | awk '{print $4}' | grep -Eq "[:.]${API_PORT}$"; then healthy=true; break; fi
  sleep 2
done
[[ "$healthy" == true ]] || rollback "service/listener health check failed"
log "Update completed successfully. Other Node instances were not restarted."
echo "Service: systemctl status $SERVICE"
echo "Logs: journalctl -u $SERVICE -f"
echo "Backup: $BACKUP_DIR"
echo "Previous release retained: $OLD_TARGET"
