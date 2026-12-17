# Inbound usage 0 B fix
- Root cause: Node forced `policy.system.statsInboundUplink/Downlink = false`, so Xray never created `inbound>>>tag>>>traffic>>>*` counters and every inbound stayed at 0 B.
- Node: `checkPolicy()` now always enables inbound + outbound stats (+ Go regression test).
- Panel: runtime config sent to Xray nodes forces the same flags, so OLD Node builds are fixed after a Panel update + node reconnect/restart (no Node upgrade required).
- Panel: user-usage coefficient handling never drops read traffic (counters are read with reset=True): invalid/undecodable multipliers fall back to the Node rate, >1000 is clamped.
- Panel: creating a policy row seeds `used_bytes` from existing history instead of 0.

# TLS certificate fix (multi-address)
- install.sh: certificate SAN now always contains localhost, 127.0.0.1, ::1, every global interface IP, the public address and --san-entries (deduplicated).
- install.sh: public-IP detection tries several providers and validates the result.
- install.sh: reinstall/update with an existing certificate now WARNS (with the exact fix command) if the certificate does not cover the listen/public IPs.
- New scripts/regen-cert.sh: re-issues the self-signed certificate with extra --ip/--dns entries, backs up the old pair and restarts the node.
- install.sh: fixed unreliable certificate checks. `openssl x509 -checkip/-checkhost` exit 0 even when the name does NOT match, so the old "does not cover IP" safeguards never triggered; they now parse openssl's verdict (`cert_covers`).
- install.sh: reinstall (non --update) auto re-issues an incomplete self-signed certificate with a backup; `--update` and user-supplied certificates are only warned about / left untouched.
