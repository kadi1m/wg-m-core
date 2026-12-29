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

```sh title="On the hub"
sudo wg-m-core key add {{PRODUCT}} {{KEY_NAME}} --scopes device:read --days {{DAYS}}
```

## Remove a key

This shows the ID of every key:

```sh title="On the hub"
sudo wg-m-core key list
```

```sh title="On the hub"
sudo wg-m-core key revoke {{KEY_ID}}
```

**To replace a key**, add a second one, switch your app over, and revoke the first.

**If a key leaks**, revoke it; that works at once. Whoever has it also needs to be on the VPN to use it.

## Limits

| What | Limit |
|---|---|
| devices of a product | 50, unless the hub is [set up](../settings/) otherwise |
| rules of a product | 200 |
| changes by a product | 60 at once, then one a second |
| requests from one address | 120 at once, then 20 a second |
| connections from one address | 64; a new one closes the oldest |

With too many changes or requests, the answer is a 429 with a `Retry-After` header: the number of seconds to wait. The limits of one product do not affect another, and your own commands on the hub have none.
