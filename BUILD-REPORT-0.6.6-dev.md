# Build report — PasarGuardPro Node 0.6.6-dev

## Source changes
- Fixed the MTProto process supervisor's restart decision. It now snapshots whether the process exited unexpectedly before canceling its context.
- Added strict DNS fronting-domain validation (label syntax and length, FQDN requirement, IP rejection).
- Added tests covering malformed DNS names and unexpected `mtg` process exits.

## Validation
- `gofmt` on modified Go files: PASS.
- Isolated MTProto package tests using the installed Go 1.23 toolchain: PASS, five consecutive runs.
- Full Node module tests/build: BLOCKED. `go.mod` requires Go 1.27.3, while this environment has Go 1.23.2; toolchain download is unavailable.
- No live MTG binary, firewall, public endpoint, or Telegram client connectivity test was performed.
