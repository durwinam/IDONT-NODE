# IDONT-NODE 0.2.3

## Packaging and release consistency
- Align release marker, installer fallback, README badge and release documentation to 0.2.3.
- Set executable Git modes on `install.sh` and `update.sh`.
- Fixes the updater source executable check used by per-instance maintenance helpers.

## Compatibility
- No intentional changes to Go runtime logic, Panel integration, API/gRPC/REST contracts, API keys, TLS, MTProto, Xray, WireGuard, service identity, installation paths, environment variables, ports or persistent data.
- Existing instances are not modified by publishing this source release.

## Build status
- Binary artifacts are produced by the GitHub Actions release workflow.
- Build success is pending the workflow result; no successful compile or live VPS test is claimed here.
