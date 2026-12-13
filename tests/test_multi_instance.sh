#!/usr/bin/env bash
set -Eeuo pipefail
ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
bash -n "$ROOT/install.sh"
bash -n "$ROOT/update.sh"
bash "$ROOT/install.sh" install --help | grep -q -- '--name NAME'
bash "$ROOT/update.sh" --help | grep -q 'update <instance-name>'
set +e
bash "$ROOT/update.sh" --name 'bad/name' >/dev/null 2>&1
update_status=$?
bash "$ROOT/install.sh" install --name 'bad/name' >/dev/null 2>&1
install_status=$?
set -e
[[ "$update_status" -eq 2 ]] || { echo "Invalid update instance name was not rejected (status=$update_status)" >&2; exit 1; }
[[ "$install_status" -eq 1 ]] || { echo "Invalid install instance name was not rejected (status=$install_status)" >&2; exit 1; }
grep -q 'Environment=NODE_INSTANCE_NAME=${NODE_NAME}' "$ROOT/install.sh"
grep -q 'Environment=NODE_UPDATE_HELPER=${UPDATE_HELPER}' "$ROOT/install.sh"
grep -q 'systemctl enable "${APP_NAME}.service"' "$ROOT/install.sh"
grep -q 'idont-node-update-' "$ROOT/controller/rest/mtproto_listener.go"
grep -q 'BACKUP_ROOT="/var/backups/idont-node/$NODE_NAME"' "$ROOT/update.sh"
echo 'PASS: installer/updater shell syntax, CLI help, invalid-name rejection in install/update, instance environment, auto-enable and per-instance backup checks.'
