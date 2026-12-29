---
title: Join a container
description: Put one app on the network without its machine.
---

A sidecar puts a single app on the VPN. The app publishes no ports, and its machine stays off the network.

## 1. Make a join key

```sh title="On the hub"
sudo wg-m-core device add {{APP}} --kind node
```

Copy the line that starts with `WGMCORE_JOIN=`. It is a secret and is shown only once.

## 2. Save it next to the app

Go to the folder with the app's compose file. This asks for the line, without showing it:

```sh title="On the app's machine"
bash -c 'umask 077; read -rsp "Paste the WGMCORE_JOIN line: " J && echo "$J" >> .env && echo'
```

## 3. Add the sidecar

This is the whole compose file. If the app has one already, keep its other settings, but not its `ports` and `networks`.

```yaml title="docker-compose.yml"
services:
  wg-m-core:
    image: ghcr.io/kadi1m/wg-m-core:latest
    cap_drop: [ALL]
    cap_add: [NET_ADMIN]
    security_opt: ["no-new-privileges:true"]
    read_only: true
    tmpfs: [/run, /data]
    environment:
      WGMCORE_ROLE: node
      WGMCORE_JOIN: ${WGMCORE_JOIN}
      WGMCORE_OPEN: "{{APP_PORT}}"
    restart: unless-stopped

  app:
    image: {{IMAGE}}
    network_mode: "service:wg-m-core"
    depends_on:
      wg-m-core:
        condition: service_started
        restart: true
    restart: unless-stopped
```

```sh title="On the app's machine"
docker compose up -d
```

The app is now on the VPN. This shows its address:

```sh title="On the hub"
sudo wg-m-core device list
```

It shares the sidecar's network. If it still needs `ports` or `networks`, put them on the sidecar.

[Rules on the hub](../access/) decide who may reach it, as for any other machine.

## A whole server in Docker

For a server without systemd, use [node.compose.yml](https://github.com/kadi1m/wg-m-core/blob/main/deploy/node.compose.yml) with the same join key.
