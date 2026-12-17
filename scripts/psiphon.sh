#!/usr/bin/env bash
# Runs psiphon-tunnel-core on a node as a local SOCKS proxy (x86_64, systemd).
# Usage: sudo ./psiphon-node.sh <psiphon-config.json> [country e.g. DE] [socks-port]
# The config (with your PropagationChannelId / SponsorId) must be supplied by you.
set -euo pipefail
config="${1:?usage: $0 <psiphon-config.json> [country] [port]}"
country="${2:-}"
port="${3:-1080}"
[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
[[ $(uname -m) == x86_64 ]] || { echo "only x86_64 is supported" >&2; exit 1; }

dir=/opt/psiphon
install -d -m 700 "$dir/data"
curl -fL --retry 3 --connect-timeout 10 --max-time 300 -o "$dir/psiphon-tunnel-core.new" \
  https://raw.githubusercontent.com/Psiphon-Labs/psiphon-tunnel-core-binaries/master/linux/psiphon-tunnel-core-x86_64
chmod 755 "$dir/psiphon-tunnel-core.new"
mv -f "$dir/psiphon-tunnel-core.new" "$dir/psiphon-tunnel-core"

python3 - "$config" "$dir/config.json" "$country" "$port" "$dir/data" <<'PY'
import json, sys
source, target, country, port, data = sys.argv[1:]
cfg = json.load(open(source))
cfg.update(LocalSocksProxyPort=int(port), EgressRegion=country.upper(), DataRootDirectory=data)
json.dump(cfg, open(target, "w"), indent=2)
PY
chmod 600 "$dir/config.json"

cat > /etc/systemd/system/psiphon.service <<UNIT
[Unit]
Description=Psiphon local SOCKS proxy
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=$dir/psiphon-tunnel-core -config $dir/config.json
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable psiphon
systemctl restart psiphon
sleep 3
systemctl is-active --quiet psiphon || { echo "psiphon failed to start: journalctl -u psiphon" >&2; exit 1; }
echo "Psiphon SOCKS on 127.0.0.1:$port"
