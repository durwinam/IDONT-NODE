# IDONT-NODE — Live Inbound Reactivation

## Scope
Preserves the existing PasarGuard inbound JSON/schema and all Node features. Only the runtime application path for whole-inbound additions/removals is changed.

## Implemented
- Added Xray HandlerService AddInbound and RemoveInbound calls to the existing Node Xray API adapter.
- Extended live config planning to detect whole-inbound additions/removals by exact inbound tag.
- Converts the existing PasarGuard inbound JSON through the installed Xray executable (`xray convert pb`) and passes the resulting protobuf InboundHandlerConfig to Xray. No alternate inbound schema or hand-built protocol config is introduced.
- Existing inbound listener edits remain restart-only; this avoids partial mutation of TLS, transport, sniffing, allocation, and protocol settings.
- User account lists are excluded from listener-change comparison because existing user synchronization remains on AlterInbound. Excluded/manual inbounds remain protected from live mutation.
- Updates Node's in-memory config only after all planned live API calls succeed.
- Added planner/conversion coverage for inbound add/remove.

## Validation
- `gofmt` applied to all modified Go files.
- Go unit tests could not run: this source requires Go 1.27.3, while the environment only has Go 1.23.2; downloading the required toolchain failed because outbound DNS/network access is unavailable.
- No live Xray process/VPS test was available. Treat this as a staging build candidate, not a production-verified release.
