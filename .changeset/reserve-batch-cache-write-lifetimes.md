---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Reserve the cache writes of a batch input line at the rate of the lifetime that the line asks for, so that the hold of a batch with 1-hour or 5-minute writes is not below the estimates of its lines. A file that was uploaded earlier reserves its input as 1-hour writes.
