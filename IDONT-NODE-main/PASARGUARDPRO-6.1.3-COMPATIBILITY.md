# PasarGuardPro 6.1.3 Node compatibility

The per-node inbound enablement/quota feature is enforced by the Panel when it prepares the Xray configuration sent through the existing Node `Start` lifecycle RPC. Disabled or quota-exhausted inbound tags are omitted from that node's runtime `inbounds` array. The canonical Core configuration in the Panel database is not modified. Re-enabling a policy sends the original inbound back on the next apply.

No Node RPC or protobuf schema change is required for this feature: the Node receives a standard Xray configuration and uses its existing live-config apply path where supported, falling back to the existing start/reconcile lifecycle. The internal Node protocol version therefore remains unchanged in this compatibility release.

The Node archive is included separately so deployments can keep Panel and Node packages independent. Do not force-reinstall or downgrade a healthy Node solely to apply the Panel-side policy feature.
