---
"@servers/accounts-api": patch
---

Cancel pending database hostname lookups when the pool closes. A positive `pool_min_conns` with a hostname that never resolves no longer holds shutdown until `connect_timeout`, and the pool rejects new lookups and dials once it closes.
