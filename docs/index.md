---
title: Overview
description: A small private network for your servers, laptops and phones.
---

wg-m-core is a small private network for your servers, laptops and phones, built on WireGuard. You install a **hub** on one server, and every other machine joins by pasting one line.

- **One line to join.** It works once, expires within the hour and only talks to your hub.
- **Closed by default.** Machines cannot reach each other until the hub allows it, and then only on ports that the machine itself has opened.
- **Keeps working.** WireGuard runs in the Linux kernel, so connections survive while the hub's container is stopped or updated.
- **An API for your apps.** Each app gets its own key and manages only its own devices.

:::note
This is young software, and nobody independent has audited it yet. Read the [security notes](https://github.com/kadi1m/wg-m-core/blob/main/.github/SECURITY.md) before you rely on it.
:::

Start by [installing the hub](./install/), then [add a machine](./join/).
