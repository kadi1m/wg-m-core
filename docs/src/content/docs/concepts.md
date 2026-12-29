---
title: Devices and rules
description: What a device is, why its config is shown once, and what a connection between two machines needs.
---

## Devices

A device is a laptop, a phone or a server on the network. Its `kind` is `device` for something a person uses and `node` for a server.

:::caution[Configs are shown once]
The hub does not keep private keys. If a config is lost, rotate the device to get a new one. It keeps its name, address and rules.
:::

## Rules

Devices of a product cannot reach each other until a rule says so. A connection then needs two things:

1. a rule on the hub that lets one reach the other, which you manage with this API;
2. an open port on the machine at the other end, which only that machine decides.

A rule works in one direction: it lets `from` start connections to `to`, and the answers come back. Taking it away also cuts connections that are already open.

`all` stands for your whole product, including devices you add later. A rule to `all` leads to nodes only, never to a person's laptop or phone.

## Health

`/healthz` says that the service runs, and `/readyz` that the network is as it should be. They need no key, but like everything here they answer only over the VPN.
