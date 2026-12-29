# Changelog

Versions follow [semantic versioning](https://semver.org). Before 1.0, a new middle number may need changes on your side; they are listed here.

## [0.1.0] - unreleased

First release.

- A hub in a container that runs a WireGuard network and owns the device list.
- An installer that finds the server's public address and asks if it is right.
- One-line joining for Linux, and as an experiment for Windows, with one-time invites.
- Machines are closed to each other by default: the hub allows who talks to whom, and each machine opens its own ports, or lets the hub do that with `trust-master on`.
- `wg-m-core update` for joined machines, which goes back when the new version does not connect.
- A sidecar for putting a single container on the network.
- An API with a key per product, an audit log and metrics.
