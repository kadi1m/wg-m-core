---
title: Troubleshooting
description: What still works when something is down, and where to look.
---

## A machine does not connect

```sh title="On that machine"
sudo wg-m-core status
```

If there is no answer from the hub, check that UDP port 51821 is open on the hub, also in your provider's firewall.

## The join line does nothing

- `public key does not match`: the server that answered is not your hub. Check the address in the line.
- `the hub refused`: the code is used up, expired or cancelled. Make a new invite.
- No answer at all: TCP port 51821 is closed on the way to the hub.

## It is connected, but a port does not answer

Both sides have to agree. On the hub, `wg-m-core rules` must have a line for the pair. On the other machine, `sudo wg-m-core ports` must list the port, and the app must listen on the VPN address or on all addresses, not only on `127.0.0.1`.

## When the hub is down

- **Only its container**: connections and rules stay. You cannot add, allow or revoke until it is back.
- **The whole server**: there is no VPN until Docker has started again, and idle machines can take about a minute to notice. Keep another way in, such as public SSH or your provider's console.

## Remove a machine

```sh title="On that machine"
sudo wg-m-core leave
```

```sh title="On the hub"
sudo wg-m-core device revoke {{MACHINE}}
```

If the machine is gone, the second command is enough.

## Remove the hub

```sh title="On the hub"
cd /opt/wg-m-core && sudo docker compose -f hub.compose.yml down && sudo docker compose -f hub.compose.yml run --rm wg-m-core down
```
