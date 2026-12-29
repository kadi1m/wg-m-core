---
title: Install the hub
description: Put the hub on one server, then add your own phone or laptop.
---

The hub runs on one server that every other machine can reach.

## What you need

- A Linux server with a public address and kernel 5.6 or newer
- [Docker](https://docs.docker.com/engine/install/)
- Port 51821 open for **UDP and TCP**, also in your provider's firewall

## Install

```sh title="On the hub"
curl -fsSL https://github.com/kadi1m/wg-m-core/releases/latest/download/install-hub.sh | sudo sh -s -- {{SERVER}}
```

It ends with the hub's status, which should say `ready`. From now on, `sudo wg-m-core` on this server controls the network.

## Add your phone

It may use whatever your machines have open.

```sh title="On the hub"
sudo wg-m-core device add phone --qr
```

Scan the code in the [WireGuard app](https://www.wireguard.com/install/). It is a secret and is shown only once.

## Add your PC

```sh title="On the hub"
sudo wg-m-core device add my-pc
```

Copy what it prints, from `[Interface]` to the last line. In the [WireGuard app](https://www.wireguard.com/install/), choose **Add empty tunnel**, replace everything in the big box with what you copied, and save. Then click **Activate**.

## Back it up

This holds the hub's key and the device list. Without that key, every device needs a new config. This logs in to the server as root.

```sh title="On your PC"
scp -r root@{{SERVER}}:/opt/wg-m-core/data wg-m-core-backup
```

## Keep the key of an older hub

Only if you already run a WireGuard hub by hand. Take its interface down first. Then, before you install, this asks for its private key:

```sh title="On the hub"
sudo bash -c 'umask 077; mkdir -p /opt/wg-m-core/data && read -rsp "Private key of the old hub: " K && echo "$K" > /opt/wg-m-core/data/hub.key && echo'
```

After installing, add each device that it had. Their configs stay the same.

```sh title="On the hub"
sudo wg-m-core device add {{PC}} --address {{ADDRESS}} --public-key {{PUBLIC_KEY}}
```
