---
title: Update
description: Update the hub first, then each machine.
---

## The hub

```sh title="On the hub"
sudo wg-m-core update
```

It gets the newest version from GitHub. Settings, devices and connections stay.

### From 0.1.2 or older

Those do not have this command yet. Run the installer once more, and from then on it works:

```sh title="On the hub"
curl -fsSL https://github.com/kadi1m/wg-m-core/releases/latest/download/install-hub.sh | sudo sh
```

### A certain version

```sh title="On the hub"
sudo wg-m-core update {{VERSION}}
```

## Each machine

```sh title="On each machine"
sudo wg-m-core update
```

It gets the program from your hub, over the VPN. If the new version does not connect, it goes back to the old one. If you took the hub back to an older version, add `--older`.

This shows which version each machine runs:

```sh title="On the hub"
sudo wg-m-core device list
```

`update it` in that list means that the machine is too old to tell the hub about itself.

## An app in a container

```sh title="On the app's machine"
docker compose pull && docker compose up -d
```

## What changed

The [changelog](https://github.com/kadi1m/wg-m-core/blob/main/CHANGELOG.md) lists every version, and anything you need to do.
