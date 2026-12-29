# wg-m-core

[![checks](https://github.com/kadi1m/wg-m-core/actions/workflows/ci.yml/badge.svg)](https://github.com/kadi1m/wg-m-core/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/kadi1m/wg-m-core)](https://github.com/kadi1m/wg-m-core/releases)
[![licence: MIT](https://img.shields.io/badge/licence-MIT-blue)](LICENSE)

A small private network for your servers, laptops and phones, built on WireGuard. You install a **hub** on one server, and every other machine joins by pasting one line.

- **One line to join.** `wg-m-core invite` prints it. It works once, expires within the hour and only talks to your hub.
- **Closed by default.** Machines cannot reach each other until the hub allows it, and then only on ports that the machine itself has opened.
- **Keeps working.** WireGuard runs in the Linux kernel, so connections survive while the hub's container is stopped or updated.
- **An API for your apps.** Each app gets its own key and manages only its own devices.

> [!NOTE]
> This is young software, and nobody independent has audited it yet. Read [SECURITY.md](SECURITY.md) before you rely on it.

## Quick start

**1. Install the hub** on a Linux server (kernel 5.6 or newer) with a public address and [Docker](https://docs.docker.com/engine/install/). Port 51821 must be open for UDP and TCP, also in your provider's firewall.

```sh
curl -fsSL https://github.com/kadi1m/wg-m-core/releases/latest/download/install-hub.sh | sudo sh -s -- 203.0.113.5
```

Use the server's own address or name instead of `203.0.113.5`.

**2. Add your own phone or laptop.** These may use whatever your machines have open.

```sh
sudo wg-m-core device add phone --qr              # scan it in the WireGuard app
sudo wg-m-core device add laptop > laptop.conf    # import it in the WireGuard app
```

**3. Add a machine.** On the hub:

```sh
sudo wg-m-core invite --open 22
```

Paste the line it prints on the new machine. When it is done, it says:

```
connected: this machine is web, at 10.99.0.11
open to the VPN on this machine: 22
```

## Who can reach what

A connection needs a yes from both sides:

| Who decides | What | Commands |
|---|---|---|
| **The hub** | who may talk to whom | `allow web db`, `allow all`, `deny web db`, `rules` |
| **Each machine** | which of its ports are open | `open 5432,53/udp`, `close 5432`, `ports` |

```sh
sudo wg-m-core allow web db       # on the hub
sudo wg-m-core open 5432          # on db
```

- Your own phones and laptops may talk to every machine, on the ports open there. Machines can never start a connection to them unless you allow it by name.
- `all` means every machine. The hub is not part of it: `allow web hub` lets `web` use the ports that are open on the hub.
- Taking either yes back also cuts connections that are already open.
- Ports without `/udp` are TCP. Ping works wherever the hub allows it.

**Letting the hub open ports.** So you do not have to log in to each machine, a machine can hand this over:

```sh
sudo wg-m-core trust-master on    # on db, or add --trust-master to the invite
sudo wg-m-core open db 5432       # from now on this works on the hub
```

It is off unless you turn it on, because it means that whoever controls the hub can open that machine. `trust-master off` ends it, and what is open then stays open until you close it.

## Joining machines

| Invite | For |
|---|---|
| `invite` | one server, named after its own host name |
| `invite db --address 10.99.0.2` | a name and address you pick |
| `invite --uses 5 --hours 24` | five servers with the same line |
| `invite --open 22 --trust-master` | choosing its open ports, and trusting the hub, in the same line |
| `invite laptop --kind device` | your own PC |
| `invite db --replace` | setting `db` up again, with the same name, address and rules |
| `invite list`, `invite cancel ID` | |

- **Linux** needs systemd, `curl` and a kernel with WireGuard (Ubuntu 20.04, Debian 11 or newer). No Docker. If `ufw` is on, it is told to let the VPN through; the ports above still decide.
- **Windows is experimental.** Paste the line in PowerShell as administrator. Windows Firewall decides what is open there, so `open` and `trust-master` do not apply.
- **macOS and anything else with WireGuard**: use `device add`.

On a joined machine, `sudo wg-m-core status` shows the connection, `update` gets the version the hub has, and `leave` takes it off the network.

Treat the line as a password until it is used. New machines are not on the VPN yet, so they reach the hub on TCP port 51821 of its public address. That port only answers while an invite is open.

### One app instead of a whole machine

Copy the `wg-m-core` service from [sidecar.compose.yml](deploy/sidecar.compose.yml) into the app's compose file and give the app `network_mode: "service:wg-m-core"`. The app is on the VPN without publishing any ports, and its machine is not. Set its port in `WGMCORE_OPEN`.

`wg-m-core device add NAME --kind node` prints the `WGMCORE_JOIN` line for it. For a whole server without systemd, use [node.compose.yml](deploy/node.compose.yml).

## Updating

Update the hub first, with the same line as the first time but without the address. Settings and connections stay.

```sh
curl -fsSL https://github.com/kadi1m/wg-m-core/releases/latest/download/install-hub.sh | sudo sh
```

Then on each machine:

```sh
sudo wg-m-core update
```

It gets the program from your hub, over the VPN, and goes back to the old one if the new one does not connect. `wg-m-core device list` shows which version each machine runs.

**Back up `/opt/wg-m-core/data` on the hub.** It holds the hub's key and the device list. Without that key, every device needs a new config.

## API for your apps

`http://10.99.0.1:8090`, reachable only over the VPN. Each product gets its own key and sees and changes only its own devices.

```sh
sudo wg-m-core key add myapp backend            # shown once
curl -H "Authorization: Bearer wgk_live_..." http://10.99.0.1:8090/v1/devices
```

The [API docs](https://kadi1m.github.io/wg-m-core/) list every call; [openapi.yaml](docs/openapi.yaml) is the same for programs. Keys, invites and the hub's own ports can only be managed on the hub, not over the network.

To try it from a Windows PC on the VPN, run [test/api.ps1](test/api.ps1).

## Settings

The hub's go in `/opt/wg-m-core/.env`; run `install-hub.sh` again after a change.

| Hub | Default | |
|---|---|---|
| `WGMCORE_ENDPOINT` | set by the installer | public address, port optional |
| `WGMCORE_SUBNET`, `WGMCORE_ADDRESS` | `10.99.0.0/24`, `10.99.0.1` | fixed once there are devices |
| `WGMCORE_PORT` | `51821` | |
| `WGMCORE_API_PORT` | `8090` | |
| `WGMCORE_TRUSTED_INTERFACES` | none | lets containers on the hub's machine use the API and the VPN, such as `docker0,br-*` |
| `WGMCORE_MAX_DEVICES_PER_PRODUCT` | `50` | |

| Node in Docker | |
|---|---|
| `WGMCORE_JOIN` or `WGMCORE_JOIN_FILE` | from `device add NAME --kind node`; a secret |
| `WGMCORE_OPEN` | ports that are always open, such as `80,53/udp` |
| `WGMCORE_TRUST_MASTER` | `on` lets the hub open and close ports |

To keep the key of a WireGuard hub you already have, put it in `/opt/wg-m-core/data/hub.key` before the first start, and take the old interface down.

## When something is down

- **The hub's container**: connections and rules stay. You cannot add, allow or revoke until it is back.
- **The hub's machine**: no VPN until Docker has started again. Keep another way in, such as public SSH or your provider's console.
- **Remove the hub**: in `/opt/wg-m-core`, `docker compose -f hub.compose.yml down`, then `docker compose -f hub.compose.yml run --rm wg-m-core down`.

## Not built

Direct links between machines (they talk through the hub), updating all machines at once, joining macOS with one line, more than one hub, IPv6 inside the VPN, and a web page.

## Development

```sh
bash test/run.sh           # unit tests, then every end-to-end part in throwaway containers
bash test/run.sh rules     # one part
```

Needs Go, Docker and a kernel with WireGuard; Docker Desktop works. To run your own build, `docker build -t wg-m-core:latest .`, save it with `docker save wg-m-core:latest | gzip > wg-m-core.tar.gz`, copy it and [install-hub.sh](deploy/install-hub.sh) into one folder on the server and run the script there.

The API docs are a [Starlight](https://starlight.astro.build) site in `docs`: `npm ci` and `npm run dev` there show it on your own PC.

After changing dependencies, run `sh scripts/licenses.sh`. To release, add the version to [CHANGELOG.md](CHANGELOG.md) and push a tag such as `v0.1.0`.

## Licence

[MIT](LICENSE). The libraries in the program have [their own licences](THIRD_PARTY_LICENSES.txt), which `wg-m-core licenses` also prints.

wg-m-core is part of Monahan services, which is the `m` in its name. It is not made or endorsed by the WireGuard project. "WireGuard" is a registered trademark of Jason A. Donenfeld.
