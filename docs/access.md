---
title: Control access
description: A connection needs a yes from the hub and an open port on the machine.
---

Everything starts closed. A connection between two machines needs a yes from both sides:

| Who decides | What | Commands |
|---|---|---|
| **The hub** | who may talk to whom | `allow`, `deny`, `rules` |
| **Each machine** | which of its ports are open | `open`, `close`, `ports` |

Fill in the two machines and the port, then run both commands:

```sh title="On the hub"
sudo wg-m-core allow {{FROM}} {{TO}}
```

```sh title="On {{TO}}"
sudo wg-m-core open {{PORT}}
```

## On the hub

| Command | | Example |
|---|---|---|
| `allow {{FROM}} {{TO}}` | `{{FROM}}` may start connections to `{{TO}}`, not the other way round | `sudo wg-m-core allow {{FROM}} {{TO}}`<br>`allowed: {{FROM}} to {{TO}}, on the ports open there (on that machine: wg-m-core open 5432)` |
| `allow all` | every machine may reach every machine | `sudo wg-m-core allow all`<br>`allowed: all to all, on the ports open there (on that machine: wg-m-core open 5432)` |
| `allow all {{TO}}` | every machine may reach `{{TO}}`, including ones that join later | `sudo wg-m-core allow all {{TO}}`<br>`allowed: all to {{TO}}, on the ports open there (on that machine: wg-m-core open 5432)` |
| `allow {{FROM}} hub` | `{{FROM}}` may use the ports that are open on the hub | `sudo wg-m-core allow {{FROM}} hub`<br>`allowed: {{FROM}} to hub, on the ports open there (on that machine: wg-m-core open 5432)` |
| `deny {{FROM}} {{TO}}` | takes an allow back | `sudo wg-m-core deny {{FROM}} {{TO}}`<br>`closed: {{FROM}} to {{TO}}` |
| `rules` | who may reach whom | `sudo wg-m-core rules`<br>`FROM  MAY REACH`<br>`all   db`<br>`web   hub` |

After a `deny`, the hub tells you if a wider rule still lets the same traffic through.

Your own phones and PCs need no rules: they may talk to every machine, on the ports open there. Machines cannot start a connection to them unless you allow it by name.

## On a machine

| Command | | Example |
|---|---|---|
| `open {{PORT}}` | opens it to the VPN | `sudo wg-m-core open {{PORT}}`<br>`open to the VPN on this machine: {{PORT}}` |
| `close {{PORT}}` | closes it again | `sudo wg-m-core close {{PORT}}`<br>`no ports are open to the VPN on this machine` |
| `open 22,53/udp` | several at once, and UDP | `sudo wg-m-core open 22,53/udp`<br>`open to the VPN on this machine: 22, 53/udp` |
| `open all` | opens every port | `sudo wg-m-core open all`<br>`every port is open to the VPN on this machine` |
| `ports` | what is open now | `sudo wg-m-core ports`<br>`open to the VPN on this machine: 22, 53/udp, 5432` |

These are only about the VPN. What the machine lets in from elsewhere stays as it was. Ports that Docker publishes work too.

Taking away either yes also cuts connections that are already open. Only the hub may always send to every machine.

Only the VPN reaches a machine's address there: something that listens on `10.99.0.11` alone is closed to the local network around it.

## Let the hub open ports

So that you do not have to log in to each machine, a machine can hand this over:

```sh title="On {{TO}}"
sudo wg-m-core trust-master on
```

From now on this works too:

```sh title="On the hub"
sudo wg-m-core open {{TO}} {{PORT}}
```

It is off unless you turn it on, because it means that whoever controls the hub can open that machine. To end it, run this there. What is open then stays open until you close it.

```sh title="On {{TO}}"
sudo wg-m-core trust-master off
```
