# PasarGuardPro Node 0.6.3-dev

- Fix MTProto process supervision ordering: desired enabled state is persisted in memory before starting the `mtg` child, so an immediate child exit is eligible for the bounded automatic restart policy.
- Apply the same state ordering when enabling an existing MTProto proxy.
- Preserve transactional rollback behavior if process startup or state persistence fails.
