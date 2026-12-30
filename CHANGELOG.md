# Changelog

Versions follow [semantic versioning](https://semver.org). Before 1.0, a new middle number may need changes on your side; they are listed here.

## [0.1.3] - 2026-12-30

- `sudo wg-m-core update` works on the hub too, and gets the newest version from GitHub. To get this command, run the installer once more.

## [0.1.2] - 2026-12-30

- The installer and the Linux line for joining draw their steps on a terminal. In a log or a pipe they stay plain lines, and `NO_COLOR` turns the colours off.
- When the hub cannot start its network, `wg-m-core status` and the installer say why. Before, both only waited.
- The installer says so when Docker is installed but not running.

## [0.1.1] - 2026-12-29

Security fixes, found in a review of 0.1.0. Update the hub first, then run `sudo wg-m-core update` on each machine.

**Fixed**

- An API key could keep the hub so busy with changes that the owner's commands timed out, even the one to revoke that key. Changes, requests and connections now have [limits](https://kadi1m.github.io/monahan-docs/wg-m-core/keys/#limits), and nothing a key sent happens after it is revoked. One product can no longer use up the rules of all others.
- Any program on a joined machine could report to the hub in its name, and so hide that a port was still open. Reports are now signed.
- While a machine joined, its other users could see the invite code in the process list. The line to paste no longer has it as an argument.
- A service that listens only on a machine's VPN address could be reached from the local network around it.
- `deny` and `close` did not stop a UDP stream that only flowed back.
- One address could slow down joining for everybody by holding connections open.
- On Windows, a user who made the program's folder beforehand could read the VPN key. If other people use such a PC, set it up again with `wg-m-core invite NAME --replace`, which also makes the old key useless.

**Changed**

- Containers on a machine no longer reach its VPN address, unless their network is in `WGMCORE_TRUSTED_INTERFACES`, which nodes in Docker now have too.
- `device list` says `update it` for a machine that still runs 0.1.0, and the hub cannot open its ports until then.
- `update` does not go back to an older version unless you add `--older`.
- An invite with a name or address keeps those for its machine, and an invite with `--replace` only replaces the device it was made for.
- The hub turns on IP forwarding for the VPN only, not for the whole machine.
- IPv6 inside the tunnel, which is not used, is dropped.

## [0.1.0] - 2026-12-29

First release.

- A hub in a container that runs a WireGuard network and owns the device list.
- An installer that finds the server's public address and asks if it is right.
- One-line joining for Linux, and as an experiment for Windows, with one-time invites.
- Machines are closed to each other by default: the hub allows who talks to whom, and each machine opens its own ports, or lets the hub do that with `trust-master on`.
- `wg-m-core update` for joined machines, which goes back when the new version does not connect.
- A sidecar for putting a single container on the network.
- An API with a key per product, an audit log and metrics.
