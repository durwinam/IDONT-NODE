# IDONT NODE 0.2.3 — Release package

This release is based on the current IDONT-NODE main source tree. Version metadata and repository packaging are aligned to 0.2.3. No Node runtime logic, Go implementation, Panel integration contract, API/gRPC/REST behavior, API-key handling, TLS behavior, MTProto/Xray/WireGuard behavior, service identity, installation paths, environment variable names, ports, or persistent data formats are intentionally changed.

Packaging correction: the Git executable mode for `update.sh` (and `install.sh`) is set to executable so the instance-scoped updater's executable-file check succeeds after source installation. The installer fallback version is aligned to 0.2.3.

The release workflow builds platform binaries using Go 1.27.3. A successful build or live-service integration is not claimed until the GitHub Actions release workflow completes successfully.
