# IDONT NODE 0.2.1 — Release package

The complete supplied Node source tree (development baseline 0.6.10-dev) is retained and published as version 0.2.1. Only release-version metadata/public version reporting is normalized. Existing Go module path, systemd service identity, installation directories, environment variables, API key handling, gRPC/REST contracts and Xray/WireGuard behavior are deliberately preserved to avoid breaking existing installations and Panel integration.

ZIP integrity and Go formatting/test availability are checked separately; a full build requires Go 1.27.3 as specified by go.mod. No successful compile or live service integration is claimed unless explicitly reported by the build environment.
