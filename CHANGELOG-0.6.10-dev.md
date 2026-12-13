# PasarGuardPro Node 0.6.10-dev

- Fixed system bandwidth sampling to include counters from interfaces created between the two sample snapshots, including newly activated WireGuard interfaces.
- Added a regression test for new-interface counter deltas.
- Retained counter-reset handling and loopback exclusion.
