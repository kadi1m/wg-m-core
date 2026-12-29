---
title: Getting started
description: Make a key, add two servers and let them talk.
---

You need a running hub and a machine that is on the VPN.

## 1. Make a key

On the hub:

```sh
sudo wg-m-core key add myapp backend
```

`myapp` is the product, `backend` is a name for this key. The key is shown once.

## 2. Make a call

From a machine on the VPN:

```sh
export KEY=wgk_live_...
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/devices
```

```json
{"devices":[]}
```

## 3. Add a server

```sh
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/devices \
  -d '{"name":"web","kind":"node"}'
```

The answer has `config`, a normal WireGuard config, and `join`, the value of `WGMCORE_JOIN` for the wg-m-core container. Both hold a private key that the hub does not keep, so store the one you need now.

## 4. Let two servers talk

Add a second one called `db`, then:

```sh
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/rules \
  -d '{"action":"allow","from":"web","to":"db"}'
```

`web` can now reach the ports that `db` has open. A machine opens them itself, with `wg-m-core open 5432` or the setting `WGMCORE_OPEN`.
