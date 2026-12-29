---
title: Settings
description: What you can set on the hub and on a node in Docker.
---

## The hub

Choose a setting and fill in its new value. This saves it and restarts the hub; connections stay.

```sh title="On the hub"
sudo sh -c 'cd /opt/wg-m-core && sed -i "/^{{SETTING}}=/d" .env && echo "{{SETTING}}={{VALUE}}" >> .env && docker compose -f hub.compose.yml up -d'
```

| Setting | Default | | Example |
|---|---|---|---|
| `WGMCORE_ENDPOINT` | set by the installer | public address, port optional | `WGMCORE_ENDPOINT=203.0.113.5` |
| `WGMCORE_SUBNET` | `10.99.0.0/24` | fixed once there are devices | `WGMCORE_SUBNET=10.50.0.0/24` |
| `WGMCORE_ADDRESS` | `10.99.0.1` | the hub's own address, also fixed | `WGMCORE_ADDRESS=10.50.0.1` |
| `WGMCORE_PORT` | `51821` | UDP for the VPN, TCP for joining | `WGMCORE_PORT=51900` |
| `WGMCORE_API_PORT` | `8090` | | `WGMCORE_API_PORT=9000` |
| `WGMCORE_TRUSTED_INTERFACES` | none | gives every container on these Docker networks what your own PC has: the API and every machine, on the ports open there | `WGMCORE_TRUSTED_INTERFACES=docker0,br-*` |
| `WGMCORE_MAX_DEVICES_PER_PRODUCT` | `50` | | `WGMCORE_MAX_DEVICES_PER_PRODUCT=200` |

## A node in Docker

| Setting | | Example |
|---|---|---|
| `WGMCORE_JOIN` | the join key of a [container](../containers/); a secret | `WGMCORE_JOIN=wgj1_eyJ2IjoxLCJuYW1l...` |
| `WGMCORE_JOIN_FILE` | or a file that holds it | `WGMCORE_JOIN_FILE=/run/secrets/wg_join` |
| `WGMCORE_OPEN` | ports that are always open | `WGMCORE_OPEN=80,53/udp` |
| `WGMCORE_TRUST_MASTER` | lets the hub open and close ports | `WGMCORE_TRUST_MASTER=on` |
| `WGMCORE_TRUSTED_INTERFACES` | lets containers on these Docker networks use the machine's own address on the VPN | `WGMCORE_TRUSTED_INTERFACES=docker0,br-*` |

Machines that joined with an invite need no settings: use the [commands](../access/) there.
