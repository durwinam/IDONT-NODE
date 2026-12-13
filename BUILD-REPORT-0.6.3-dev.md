# Build report — PasarGuardPro Node 0.6.3-dev

## Scope
This Node release supports the Panel's separate Telegram MTProto proxy manager. It does not replace or alter Xray/WireGuard user configuration generation.

## Changes
- MTProto proxy desired state is now visible to the supervisor before the `mtg` process starts. This closes a race where a child that exited immediately could be missed by the bounded restart logic.
- Enabling an existing proxy follows the same ordering.
- Startup and persistence failure paths roll back the in-memory state and remove transient config files.

## Validation
- `gofmt` completed for all changed Go files.
- Go unit tests could not execute in this environment: the module requires Go 1.27.3, the installed compiler is Go 1.23.2, and the required toolchain download was unavailable.
- A real `mtg` binary, firewall reachability, and Telegram client connection must be validated on the target Node.
