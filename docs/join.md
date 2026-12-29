---
title: Join machines
description: Paste one line on a machine to put it on the network.
---

```sh title="On the hub"
sudo wg-m-core invite --open 22
```

It prints one line for Linux and one for Windows. Copy the right one and paste it on the new machine. When it is done, it says:

```txt title="On the new machine"
connected: this machine is web, at 10.99.0.11
open to the VPN on this machine: 22
```

That is all. The machine takes its own host name, and connects again by itself at every boot.

## Pick its name and ports

```sh title="On the hub"
sudo wg-m-core invite {{MACHINE}} --open {{PORTS}}
```

## Several machines with one line

```sh title="On the hub"
sudo wg-m-core invite --open 22 --uses {{COUNT}} --hours {{HOURS}}
```

## Your own PC

It may use every machine, on the ports open there.

```sh title="On the hub"
sudo wg-m-core invite {{PC}} --kind device
```

## Set a machine up again

After a reinstall, it gets its old name, address and rules back.

```sh title="On the hub"
sudo wg-m-core invite {{MACHINE}} --replace
```

## Cancel an invite

```sh title="On the hub"
sudo wg-m-core invite list
```

```sh title="On the hub"
sudo wg-m-core invite cancel {{INVITE}}
```

## What each system needs

- **Linux**: systemd, `curl` and a kernel with WireGuard, such as Ubuntu 20.04, Debian 11 or newer. No Docker. If `ufw` is on, it is told to let the VPN through; [open ports](../access/) still decide what gets in.
- **Windows** is experimental. Paste the line in PowerShell as administrator. Windows Firewall decides what is open there.
- **macOS and anything else with WireGuard**: [add it like a PC](../install/).

## On a joined machine

| Command | | Example |
|---|---|---|
| `status` | is it connected, and what is open | `sudo wg-m-core status`<br>`node, ready`<br>`  version     v0.1.0`<br>`  interface   wg-m-core`<br>`  address     10.99.0.11`<br>`  endpoint    203.0.113.5:51821`<br>`  handshake   5s ago`<br>`  open ports  22` |
| `update` | gets the version the hub has | `sudo wg-m-core update`<br>`==> updating from v0.1.0 to v0.1.1`<br>`updated and connected: v0.1.1` |
| `leave` | takes it off the network | `sudo wg-m-core leave`<br>`this machine has left the VPN; on the hub, run: wg-m-core device revoke NAME` |

## Is the line safe to send?

Treat it as a password until it is used. The machine makes its own private key and never sends it. The long `sha256//` part makes sure that it only talks to your hub.

New machines are not on the VPN yet, so they reach the hub on TCP port 51821 of its public address. That port only answers while an invite is open.
