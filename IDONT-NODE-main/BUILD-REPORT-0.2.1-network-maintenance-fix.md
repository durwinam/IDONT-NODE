# IDONT-NODE 0.2.1 — Network and Core Maintenance Fix

## Scope
- Kept the public Node version at `0.2.1` (`controller.NodeVersion` and `PASARGUARDPRO_NODE_RELEASE` unchanged).
- Did not modify Panel source or Panel UI.
- Added conservative Linux TCP tuning using BBR and `fq` when the running kernel advertises BBR. The setting is skipped when unsupported and can be disabled with `IDONT_NODE_SKIP_BBR=1`.
- Added explicit update-mode prerequisite checks for `curl` and `systemd-run` and installation of `sudo` when missing. These are required by the Node maintenance API used for core updates.

## Important behavior
- BBR/fq applies to TCP congestion control only. UDP-based transports keep their protocol-specific congestion behavior.
- This does not bypass VPS bandwidth limits, provider shaping, packet loss, route congestion, or client-side limitations.
- Existing `/etc/sysctl.d/99-idont-node-performance.conf` is not overwritten.

## Validation
- `bash -n install.sh`: PASS
- `bash -n update.sh`: PASS
- `bash -n scripts/install-mtg.sh`: PASS
- `go test ./...`: NOT RUN — the source requires Go 1.27.3, while the available environment has Go 1.23.2; automatic toolchain download was blocked by unavailable network/DNS.
- Full runtime validation of the Panel-to-Node `/api/node/{id}/core_update` flow requires the actual installed Node host and Panel environment; neither was modified here.
