---
title: Use the API
description: Let your own apps add devices and decide which of them may talk.
---

The API is at `http://10.99.0.1:8090`, or whatever your hub's address is. It is reachable only over the VPN, which also encrypts it. It speaks JSON.

## 1. Make a key

```sh title="On the hub"
sudo wg-m-core key add {{PRODUCT}} backend
```

A **product** sees and changes only its own devices. `backend` is a name for this key, which is shown once.

## 2. Make a call

This asks for the key, without showing it, and keeps it for the commands below:

```sh title="On a joined machine"
read -rsp "Paste the API key: " KEY; echo
```

```sh title="On a joined machine"
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/devices
```

```json
{"devices":[]}
```

## 3. Add a server

```sh title="On a joined machine"
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/devices \
  -d '{"name":"web","kind":"node"}'
```

The answer has `config`, a normal WireGuard config, and `join`, the join key for a [container](../containers/).

:::caution[Configs are shown once]
The hub does not keep private keys. If a config is lost, rotate the device to get a new one. It keeps its name, address and rules.
:::

## 4. Let two servers talk

```sh title="On a joined machine"
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/devices \
  -d '{"name":"db","kind":"node"}'
```

```sh title="On a joined machine"
curl -H "Authorization: Bearer $KEY" http://10.99.0.1:8090/v1/rules \
  -d '{"action":"allow","from":"web","to":"db"}'
```

`web` can now reach the ports that `db` has open. `all` stands for your whole product, including devices you add later. As `to`, it leads to nodes only, never to a person's laptop or phone.

## What the API cannot do

On purpose, it cannot manage keys or invites, pick addresses, open ports, or touch another product. That takes the `wg-m-core` command.

To make a client, use [openapi.yaml](https://github.com/kadi1m/wg-m-core/blob/main/docs/openapi.yaml).
