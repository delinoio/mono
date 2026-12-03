---
"ownsand-api": patch
---

Expire sandbox create idempotency keys at the exact nanosecond of creation time plus 24 hours in the lookup, the replacing upsert and the janitor. A new migration stores the expiry nanosecond remainder and backfills existing keys from their sandbox.
