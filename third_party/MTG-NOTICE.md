# Third-party component notice: mtg

PasarGuardPro Node integrates the upstream `github.com/9seconds/mtg/v2` command-line application as a separately supervised MTProto proxy process.

- Pinned version: `v2.3.0`
- Upstream: https://github.com/9seconds/mtg
- License: MIT (full text in `third_party/licenses/mtg-MIT.txt`)
- The upstream binary is built into the Node Docker images and may also be installed with `scripts/install-mtg.sh`.

The MTProto implementation is not copied into PasarGuardPro; the Node manages the external `mtg` process and its per-proxy configuration files.
