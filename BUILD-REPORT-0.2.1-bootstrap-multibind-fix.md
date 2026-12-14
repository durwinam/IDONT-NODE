# IDONT-NODE 0.2.1 — Bootstrap and multi-address listener fix

## Applied changes
- Changed documented bootstrap commands to `raw.githubusercontent.com/.../main/install.sh`, avoiding the unpublished `v0.2.1` raw-file ref.
- Installer first tries the matching `v<VERSION>` source archive; when unavailable it falls back to the `main` archive only after verifying `PASARGUARDPRO_NODE_RELEASE` exactly matches the installer version.
- Added `NODE_LISTEN_ADDRESSES` with comma-separated IP support while preserving `NODE_HOST` as a backward-compatible single-address setting.
- gRPC, REST and MTProto management listeners now bind to every configured local address.
- Fresh installs default to `127.0.0.1` plus the VPS primary local interface source IP rather than wildcard `0.0.0.0`.
- Added validation for wildcard mixing and for local interface assignment. A WARP/WireGuard address must be active and assigned before it can be selected.
- Added Go tests for multi-address parsing and validation.

## Validation
- `bash -n install.sh`: PASS
- `bash -n update.sh`: PASS
- `bash -n scripts/install-mtg.sh`: PASS
- `bash -n tests/test_multi_instance.sh`: PASS
- `gofmt` on modified Go files: PASS
- `go test`: NOT COMPLETED. The project requires Go 1.27.3; automatic toolchain download was blocked by the environment's unavailable network/DNS. A retry using the local Go toolchain also could not download required Go modules. No successful compile or live listener test is claimed.

## Compatibility notes
- Existing installations with `NODE_HOST=0.0.0.0` keep that setting during upgrade unless the operator explicitly changes the listen-address configuration.
- `NODE_HOST` remains supported when `NODE_LISTEN_ADDRESSES` is not set.
- No Panel API routes, payloads, API key semantics, Xray/WireGuard behavior, or instance identity paths were intentionally changed.
