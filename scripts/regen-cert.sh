#!/usr/bin/env bash
# Re-issue the Node's self-signed TLS certificate so ONE certificate is valid for
# several addresses at once (e.g. 127.0.0.1 AND the server's public IP).
#
# Usage:
#   sudo bash scripts/regen-cert.sh --name itp-node --ip 185.2.92.20 [--ip 1.2.3.4] [--dns node.example.com]
# Loopback (127.0.0.1, ::1, localhost) and every global IP found on this server's
# interfaces are always included. After it finishes, paste the printed certificate
# into the Panel (Node -> Certificate) for every node entry that points at this server.
set -Eeuo pipefail
NODE_NAME="itp-node"; SANS=()
log(){ printf '\033[1;34m[regen-cert]\033[0m %s\n' "$*"; }
fail(){ printf '\033[1;31m[ERROR]\033[0m %s\n' "$*" >&2; exit 1; }
while (($#)); do
  case "$1" in
    --name) [[ $# -ge 2 ]] || fail "--name requires a value"; NODE_NAME="$2"; shift 2 ;;
    --ip)   [[ $# -ge 2 ]] || fail "--ip requires a value";   SANS+=("IP:$2"); shift 2 ;;
    --dns)  [[ $# -ge 2 ]] || fail "--dns requires a value";  SANS+=("DNS:$2"); shift 2 ;;
    -h|--help) sed -n 2,10p "$0"; exit 0 ;;
    *) fail "Unknown argument: $1" ;;
  esac
done
[[ "$EUID" -eq 0 ]] || fail "Run as root (sudo)."
command -v openssl >/dev/null || fail "openssl is required."
ENV_FILE="/etc/$NODE_NAME/.env"
[[ -s "$ENV_FILE" ]] || fail "Instance '$NODE_NAME' not found ($ENV_FILE). Use --name."
env_val(){ grep -E "^$1\s*=" "$ENV_FILE" | tail -1 | sed -E 's/^[^=]*=\s*//; s/^"//; s/"\s*$//; s/\s+$//' || true; }
CERT_FILE="$(env_val SSL_CERT_FILE)"; KEY_FILE="$(env_val SSL_KEY_FILE)"
[[ -n "$CERT_FILE" ]] || CERT_FILE="/var/lib/$NODE_NAME/certs/ssl_cert.pem"
[[ -n "$KEY_FILE"  ]] || KEY_FILE="/var/lib/$NODE_NAME/certs/ssl_key.pem"

# Refuse to replace a CA/public certificate: only self-signed certs are rotated here.
if [[ -s "$CERT_FILE" ]]; then
  subj="$(openssl x509 -in "$CERT_FILE" -noout -subject 2>/dev/null || true)"
  iss="$(openssl x509 -in "$CERT_FILE" -noout -issuer 2>/dev/null || true)"
  [[ "${subj#subject=}" == "${iss#issuer=}" ]] || fail "Existing certificate is not self-signed (issued by a CA). Renew it with your CA instead."
fi

SAN="DNS:localhost,IP:127.0.0.1,IP:::1"
while IFS= read -r ip; do [[ -n "$ip" ]] && SAN+=",IP:$ip"; done < <(
  ip -o addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | sort -u)
for entry in "${SANS[@]}"; do SAN+=",$entry"; done
# de-duplicate
SAN="$(printf '%s' "$SAN" | tr ',' '\n' | awk '!seen[$0]++' | paste -sd, -)"
CN="$(printf '%s' "$SAN" | tr ',' '\n' | grep -E '^(IP|DNS):' | grep -v -E '127.0.0.1|::1|localhost' | head -1 | cut -d: -f2-)"
[[ -n "$CN" ]] || CN="localhost"
log "SAN: $SAN"

TS="$(date -u +%Y%m%dT%H%M%SZ)"
if [[ -s "$CERT_FILE" ]]; then
  cp -a "$CERT_FILE" "$CERT_FILE.bak.$TS"; [[ -s "$KEY_FILE" ]] && cp -a "$KEY_FILE" "$KEY_FILE.bak.$TS"
  log "Old certificate/key backed up as *.bak.$TS"
fi
install -d -m 0750 "$(dirname "$CERT_FILE")"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
  -keyout "$KEY_FILE.new" -out "$CERT_FILE.new" -days 3650 -nodes \
  -subj "/CN=$CN" -addext "subjectAltName=$SAN" 2>/dev/null
mv -f "$KEY_FILE.new" "$KEY_FILE"; mv -f "$CERT_FILE.new" "$CERT_FILE"
OWNER="$(stat -c '%U:%G' "$(dirname "$CERT_FILE")" 2>/dev/null || echo root:root)"
chown "$OWNER" "$KEY_FILE" "$CERT_FILE" 2>/dev/null || true
chmod 0640 "$KEY_FILE"; chmod 0644 "$CERT_FILE"
systemctl restart "$NODE_NAME" || fail "Certificate written but restarting '$NODE_NAME' failed. Check: journalctl -u $NODE_NAME -n 100"
log "Node restarted. Certificate SANs now:"
openssl x509 -in "$CERT_FILE" -noout -ext subjectAltName
printf '\nPaste this certificate into the Panel for EVERY node entry of this server (127.0.0.1 and public IP):\n\n'
cat "$CERT_FILE"
