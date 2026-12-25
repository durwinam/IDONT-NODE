# IDONT-NODE

> **IDONT-NODE is a fork of [PasarGuard Node](https://github.com/PasarGuard/node).** The upstream source is available at https://github.com/PasarGuard/node.

IDONT-NODE is an independently maintained Node agent for connecting a compatible Panel to Xray and supported network backends. It retains the upstream Node foundation and adds the integrations and operational tooling described below.

![Version](https://img.shields.io/badge/version-0.4.2-1687d9?style=flat-square)
![License](https://img.shields.io/github/license/durwinam/IDONT-NODE?style=flat-square)

## Installation

The installer supports multiple independent Node instances on one Linux server. Each instance has its own systemd service, Linux user/group, application directory, persistent data directory, configuration, API key, TLS files, ports, update lock, and backup directory.

### Default instance

Without `--name`, the instance is named `itp-node`:

```bash
sudo bash -c "$(curl -fsSL https://raw.githubusercontent.com/durwinam/IDONT-NODE/main/install.sh)" @ install
```

### Named instance

```bash
sudo bash -c "$(curl -fsSL https://raw.githubusercontent.com/durwinam/IDONT-NODE/main/install.sh)" @ install --name node-eu-1
```

The `--name` argument is optional. Instance names may contain letters, digits, dots, underscores and hyphens; they must start with a letter or digit and be no longer than 30 characters. The installer does not ask for the instance name interactively.

> The bootstrap URL intentionally uses `main` so installation does not fail when a version tag has not yet been published. The installer first tries the matching `v<VERSION>` source archive and safely falls back to `main` only when that tag is unavailable and the source version file matches the installer version.

### Port setup

During a fresh interactive installation, the installer asks for these two ports separately:

| Port | Suggested default | Purpose |
|---|---:|---|
| Node service | `62050` | Panel-to-Node gRPC/REST connection |
| MTProto management API | `62051` | Authenticated HTTPS management API |

For each port, enter any unused TCP port from `1` through `65535`, or press Enter to accept the suggested default. The ports must be different. The installer checks for listeners and rejects occupied or duplicate ports before activating the service. The selected values are stored in that instance's `.env` file.

Other setup options include gRPC or REST transport, generated or supplied TLS certificates, API key generation, listen/public addresses, SAN entries, optional Panel IP/CIDR firewall restrictions, and Xray release selection. By default, a fresh install binds to `127.0.0.1` plus the VPS's primary local interface IP (not `0.0.0.0`). You can explicitly bind to additional local/WARP interface IPs with `--listen-addresses "127.0.0.1,10.8.0.2,192.168.1.10"`. Every address must actually be assigned to a local interface; a public NAT address that is not assigned locally cannot be used as a bind address.

Example for a VPS with a WireGuard/WARP interface (replace the example addresses with addresses actually assigned on the server):

```bash
sudo bash -c "$(curl -fsSL https://raw.githubusercontent.com/durwinam/IDONT-NODE/main/install.sh)" @ install --listen-addresses "127.0.0.1,192.0.2.10,10.8.0.2"
```

### TLS certificate and addresses

The installer generates one self-signed certificate valid for **every** address the Panel may use: `localhost`, `127.0.0.1`, `::1`, all global IPs on the server's network interfaces, the detected/`--public-address` value and any `--san-entries`. The Panel verifies the address you enter against this list, so a node can be added as `127.0.0.1` or by its public IP with the same certificate.

- Re-running the installer on an existing server automatically re-issues an incomplete **self-signed** certificate (old pair is backed up as `*.bak.<time>`); paste the newly printed certificate into the Panel. `--update` never rotates the certificate; it only warns.
- Behind NAT or with an unusual public IP: `--public-address <IP>` at install time, or later `sudo bash scripts/regen-cert.sh --name <instance> --ip <IP>`.
- Certificates you supply with `--cert-path/--key-path` are never replaced.

## Instance layout

For an instance named `node-eu-1`, the defaults are:

| Resource | Instance-specific value |
|---|---|
| systemd service | `node-eu-1.service` |
| application/releases/source | `/opt/node-eu-1` |
| persistent runtime data | `/var/lib/node-eu-1` |
| configuration and `.env` | `/etc/node-eu-1` |
| Linux user and group | `node-eu-1` |
| updater helper | `/usr/local/sbin/idont-node-update-node-eu-1` |
| backup directory | `/var/backups/idont-node/node-eu-1` |

The default instance uses the same layout with `itp-node` in place of `node-eu-1`. Do not manually reuse the same ports or custom paths across instances.

## Features

### Node foundation
- Panel-connected Node agent with gRPC and REST transport options.
- Xray-backed proxy management and user synchronization.
- Traffic and user statistics collection.
- Node health reporting and backend lifecycle management.
- TLS-protected Node-to-Panel communication.
- WireGuard backend support present in the source tree.

### IDONT-NODE integrations
- Independent MTProto management API over HTTPS, protected by TLS and the instance API key.
- MTProto proxy lifecycle integration using the MTG runtime.
- Persistent MTProto proxy state and restoration of enabled proxies after Node restart.
- Separate configurable Node and MTProto API ports.
- Port-range, port-collision, and duplicate-port validation.
- Certificate/private-key validation and public-address SAN validation.
- Optional UFW allow-listing for a trusted Panel IP/CIDR.
- Versioned Node release deployment, health checks, and per-instance rollback.
- Panel-triggered Node updates routed to the matching instance helper.

Protocol availability depends on the deployed Xray core, backend configuration, and connected Panel. This documentation does not claim that every protocol is implemented natively by the Node agent.

## Updating

Update one instance at a time by naming it explicitly, or update every managed IDONT-NODE native systemd instance in one command:

```bash
sudo update node-eu-1
sudo update itp-node
sudo idont-node update
```

The fleet command starts a detached transient systemd service, so closing the SSH session does not stop the update. It discovers instances from their managed `/opt/<name>/source` layout, matching `/etc/<name>/.env`, release symlink and the effective systemd unit path reported by systemd (not only units stored directly under `/etc/systemd/system`). It updates instances sequentially using the existing per-instance updater, which performs its own backup, rollback and health checks. A failed instance does not prevent later instances from being attempted.

Check progress and follow the persistent log with:

```bash
sudo idont-node status
sudo idont-node logs
```

Logs are written under `/var/log/idont-node/`, with `fleet-update-latest.log` pointing to the latest run. Docker containers are intentionally excluded; update those through their own Compose deployment after verifying the image and persistent mounts.

The `update` command is installed by the Node installer. It validates the instance name and dispatches to that instance's root-owned source snapshot. Updates use an instance-specific lock and backup, preserve the instance's `.env`, API key, TLS material, persistent MTProto state, configured ports and firewall policy, then build and activate a new versioned Node release. The service and both configured listeners are health-checked. If activation or health checks fail, the updater restores that instance's previous release, environment and systemd unit. Other Node instances are not restarted by a Node-agent update.

The Panel's Node update action uses the same instance-scoped helper, selected from the environment of the running service. It cannot choose an arbitrary filesystem path or another instance.

Node-agent updates do not update Xray or MTG. The Xray core update action is separate; Xray and MTG binaries are shared system-level dependencies in this installation model, not separate copies per Node instance. A core update can therefore affect the shared runtime and should be treated as system maintenance.

## Service management

For the default instance:

```bash
sudo systemctl status itp-node
sudo journalctl -u itp-node -f
```

For a named instance:

```bash
sudo systemctl status node-eu-1
sudo journalctl -u node-eu-1 -f
```

A successful installation automatically enables the selected instance at boot, starts it immediately, and verifies that the service and both configured TCP listeners are healthy before reporting success.

## Ports and firewall

Allow the Node service port from the Panel host. Restrict the MTProto management API port to the trusted Panel network; it is authenticated and TLS-protected. Also open the individual MTProto proxy listener ports configured for client traffic.

If UFW is active, `--panel-address PANEL_IP_OR_CIDR` can be used during installation to apply a Panel allow-list. Otherwise, configure equivalent rules in your VPS/provider firewall.

## Security and operations

- Keep each instance's API key private.
- Do not expose the MTProto management API port publicly unless your security policy explicitly requires it.
- Use a certificate whose SAN covers the public address configured in the Panel.
- Restrict inbound firewall access to trusted Panel addresses wherever possible.
- Keep backups outside the VPS for disaster recovery.
- Node instances have separate configuration and state, but Xray/MTG executables and Xray assets are shared system-level dependencies.

## Project

- IDONT-NODE: https://github.com/durwinam/IDONT-NODE
- Upstream PasarGuard Node: https://github.com/PasarGuard/node

IDONT-NODE is a fork. The upstream project and its contributors retain their original attribution and license. Consult the repository `LICENSE` file and upstream project for license terms and contribution history.
