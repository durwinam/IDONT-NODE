#!/usr/bin/env bash
# IDONT-NODE: extra network tuning for more connections, faster reconnects and steadier UDP.
# Run as root on an existing server. Revert: rm /etc/sysctl.d/99-idont-node-speed.conf && reboot.
set -euo pipefail
[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
CONF=/etc/sysctl.d/99-idont-node-speed.conf
cat > "$CONF" <<'SPEED'
# IDONT-NODE speed tuning. Safe to delete.
net.ipv4.ip_local_port_range=10240 65535
net.ipv4.tcp_tw_reuse=1
net.ipv4.tcp_fin_timeout=15
net.ipv4.tcp_keepalive_time=300
net.ipv4.tcp_keepalive_intvl=30
net.ipv4.tcp_keepalive_probes=5
net.ipv4.tcp_syncookies=1
net.ipv4.tcp_no_metrics_save=1
net.ipv4.tcp_ecn=1
net.core.netdev_budget=600
net.core.optmem_max=262144
SPEED
# Apply only this file's keys (unsupported ones are skipped, never fatal).
while IFS='=' read -r k v; do
  [[ -z "$k" || "$k" == \#* ]] && continue
  sysctl -w "$k=$v" >/dev/null 2>&1 && echo "ok   $k" || echo "skip $k"
done < "$CONF"
sysctl -n net.ipv4.tcp_congestion_control net.core.default_qdisc
