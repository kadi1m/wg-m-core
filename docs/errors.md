---
title: Errors
description: What the status codes and error codes mean, and when to try again.
---

Every error looks the same:

```json
{"error":{"code":"name_in_use","message":"there is already a device with that name"}}
```

Use `code` in your program; `message` is for people and may change.

| Status | Meaning | Try again? |
|---|---|---|
| 400 | something in the request is wrong | no, fix it first |
| 401 | the key is missing, wrong, expired or revoked | no |
| 403 | the key may not do this | no |
| 404 | your product has no such device or rule | no |
| 409 | it clashes with what is there | no; for `name_in_use` after a lost answer, look the device up |
| 429 `too_many` | too many requests | yes, after the seconds in `Retry-After` |
| 503 `unavailable` | the hub could not do it, and nothing was changed | yes, after a few seconds |
| 503 `pending` | it is saved, and the hub keeps trying to put it in place | no, check `/readyz` |

## Finding a call in the logs

Every answer has an `X-Trace-Id` header, and the hub writes it in its log. Send your own `X-Trace-Id` (letters, digits, `-` and `_`, up to 64) to use an id you already have.
