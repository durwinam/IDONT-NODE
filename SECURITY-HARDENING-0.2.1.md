# IDONT-NODE Security Hardening

## Applied changes

- Set TLS minimum protocol version to TLS 1.2 while retaining TLS 1.3 support.
- Added constant-time comparison after UUID parsing for the Node REST API key and MTProto management API key checks.
- Added `Cache-Control: no-store`, `Pragma: no-cache`, and `X-Content-Type-Options: nosniff` to authenticated API responses, including MTProto responses containing proxy credentials.
- Added HTTP request/header/idle timeouts and a 32 KiB header limit to the main REST server. No response write timeout was added to the main REST server because `/logs` is a long-lived streaming endpoint.
- Added read, write, header, idle timeouts and a 32 KiB header limit to the non-streaming MTProto management HTTP server.
- Removed root-helper diagnostic output from remote HTTP error responses; details remain in the Node journal.
- Added tests for management API key rejection and no-store response headers.

## Preserved behavior

- Public Node version remains `0.2.1`.
- Existing API paths, request/response payloads, API key value, Xray inbound schema, Xray live inbound operations, MTProto process management, WireGuard behavior, and installer/service identity are unchanged.
- No new mandatory environment variables or database migrations were introduced.

## Verification limits

- `gofmt` completed for all changed Go files.
- Bash syntax checks passed for all shell scripts.
- Go tests/build could not run because the source requires Go 1.27.3 while the review environment only has Go 1.23.2. The toolchain download was unavailable.
- Live Xray/MTProto/VPS testing was not performed.
