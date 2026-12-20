---
"@servers/accounts-api": patch
---

Cancel in-flight database dials when the pool closes. A positive `pool_min_conns` against an address that never answers the TCP handshake no longer holds shutdown until `connect_timeout`.
