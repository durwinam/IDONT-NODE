# PasarGuardPro Node 0.6.8-dev

## MTProto hardening
- MTProto runtime configuration files are now written atomically with mode 0600, preventing concurrent diagnostics/startup from observing partially written TOML.
- MTProto secrets are validated as hexadecimal Telegram secrets (32-64 hex characters, with optional `ee` or `dd` prefix); malformed values fail before starting `mtg`.
- Proxy name, domain, listen address, public host, and supplied secret are normalized before validation and persistence.

## Node service resilience
- Increased the file-descriptor ceiling for high-connection workloads.
- Added a bounded task limit and restrictive default umask to the systemd unit.
- Reduced restart delay while retaining systemd's on-failure policy.

## Compatibility
- No change to the gRPC/protobuf user contract or the official Panel/Node core protocol.
- No change to the independent MTProto sidecar architecture.
