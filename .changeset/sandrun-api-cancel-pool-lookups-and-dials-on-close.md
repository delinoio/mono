---
"@servers/sandrun-api": patch
---

Cancel the host lookups and dials of the database pool that have not returned a socket when the pool closes, so a stalled initial preconnect no longer delays shutdown until the connect timeout.
