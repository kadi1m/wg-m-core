---
title: Keys and scopes
description: How to send a key, what each scope allows, and how to replace one.
---

Send the key with every request:

```
Authorization: Bearer wgk_live_...
```

| Scope | Allows |
|---|---|
| `device:read` | reading devices and rules |
| `device:write` | adding, changing and removing devices and rules |
| `metrics:read` | `/metrics` |

A new key has `device:read` and `device:write`. Choose others, or an end date, when you make it:

```sh
sudo wg-m-core key add myapp dashboard --scopes device:read --days 90
sudo wg-m-core key list
sudo wg-m-core key revoke k_...
```

**To replace a key**, add a second one, switch your app over, and revoke the first.

**If a key leaks**, revoke it; that works at once. Whoever has it also needs to be on the VPN to use it.

A product can have 50 devices unless the hub is set up otherwise. There is no limit on requests.
