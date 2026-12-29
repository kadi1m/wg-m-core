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
> This is young software, and nobody independent has audited it yet. Read [SECURITY.md](.github/SECURITY.md) before you rely on it.

## Quick start

**1. Install the hub** on a Linux server (kernel 5.6 or newer) with a public address and [Docker](https://docs.docker.com/engine/install/). Port 51821 must be open for UDP and TCP, also in your provider's firewall.

```sh
curl -fsSL https://github.com/kadi1m/wg-m-core/releases/latest/download/install-hub.sh | sudo sh
```

It finds the server's public address and asks if that is right.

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

A machine can also [let the hub open its ports](https://kadi1m.github.io/monahan-docs/wg-m-core/access/).

## Docs

**[Read the docs](https://kadi1m.github.io/monahan-docs/wg-m-core/)**: [joining machines](https://kadi1m.github.io/monahan-docs/wg-m-core/join/), [one app in a container](https://kadi1m.github.io/monahan-docs/wg-m-core/containers/), [updating](https://kadi1m.github.io/monahan-docs/wg-m-core/update/), [settings](https://kadi1m.github.io/monahan-docs/wg-m-core/settings/), [troubleshooting](https://kadi1m.github.io/monahan-docs/wg-m-core/troubleshooting/), and the [API](https://kadi1m.github.io/monahan-docs/wg-m-core/api/) with its [reference](https://kadi1m.github.io/monahan-docs/wg-m-core/reference/).

Back up `/opt/wg-m-core/data` on the hub. It holds the hub's key and the device list.

## Not built

Direct links between machines (they talk through the hub), updating all machines at once, joining macOS with one line, more than one hub, IPv6 inside the VPN, and a web page.

## Development

```sh
bash test/run.sh           # unit tests, then every end-to-end part in throwaway containers
bash test/run.sh rules     # one part
```

Needs Go, Docker and a kernel with WireGuard; Docker Desktop works. To run your own build, `docker build -t wg-m-core:latest .`, save it with `docker save wg-m-core:latest | gzip > wg-m-core.tar.gz`, copy it and [install-hub.sh](deploy/install-hub.sh) into one folder on the server and run the script there.

The program is in `cmd/wg-m-core`, and `embed.go` puts the scripts, compose files and licences inside it.

The docs are the Markdown files in `docs`, in the order of `docs.json`. The site itself is [monahan-docs](https://github.com/kadi1m/monahan-docs), which picks them up from the main branch. The API pages are made from `docs/openapi.yaml`, which the tests check against the code.

After changing dependencies, run `sh scripts/licenses.sh`. To release, add the version to [CHANGELOG.md](CHANGELOG.md) and push a tag such as `v0.1.0`.

## Licence

[MIT](LICENSE). The libraries in the program have [their own licences](THIRD_PARTY_LICENSES.txt), which `wg-m-core licenses` also prints.

The `m` in the name stands for Monahan. wg-m-core is not made or endorsed by the WireGuard project. "WireGuard" is a registered trademark of Jason A. Donenfeld.
