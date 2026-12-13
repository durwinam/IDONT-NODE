# Node 0.6.7-dev Source Audit / Build Report

## Bridge compatibility findings
The official PasarGuard Node Bridge uses `GET /` for maintenance API connectivity and calls `POST /node/update`, `POST /node/core_update`, `POST /node/geofiles`, and `POST /node/hard_reset`. The supplied Pro Node API listener previously exposed only `/mtproto/*`, so the Panel's maintenance calls had no matching handlers.

## Changes
- Added authenticated `GET /` and `/health` endpoints.
- Added `POST /node/update`, scheduling a rebuild from the installed root-owned source snapshot in a separate transient systemd unit.
- Added `POST /node/core_update`, validating the requested Xray version and scheduling the pinned official Xray installer.
- Added `POST /node/hard_reset`, scheduling a systemd restart outside the Node service cgroup.
- Added the exact Bridge route `POST /node/geofiles`, but it explicitly returns HTTP 501 because region-aware GeoIP/GeoSite updates are not implemented yet; no false success is returned.
- Installer retains a root-owned source snapshot and adds narrowly-scoped sudoers entries for the three implemented maintenance helpers.
- `NoNewPrivileges=false` is required for the unprivileged service to use only those exact sudo-allowlisted helper paths; the service remains non-root and other hardening remains enabled.

## Validation
- `bash -n install.sh` and `bash -n update.sh`: passed.
- Generated maintenance helper scripts were extracted and checked with `bash -n`: passed.
- `gofmt`: passed.
- ZIP integrity: passed.
- Go tests/build: not completed. Local Go is 1.23.2; project requires Go 1.27.3 and downloading that toolchain failed because DNS/network access is unavailable.
- No real systemd/sudoers installation or live Panel-to-Node TLS/API test was possible in this container.

## Limitations
- `/node/update` rebuilds the exact source snapshot installed on the Node. It does not fetch a newer private Pro source package by itself. A newer Pro source ZIP must first be installed/staged on the Node host.
- GeoIP/GeoSite region updates remain unsupported (HTTP 501).
- Core update and hard reset are implemented in source but need live VPS validation.
