---
"accounts-api": patch
---

Keep a top-up pending when Paddle answers a charge with a 404 that lacks the `not_found` error code. Only a provider-confirmed missing subscription fails the top-up as `no_subscription`.
