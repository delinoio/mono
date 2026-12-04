---
"sandrun-api": patch
---

Sample the request and runner gauges independently, each with its own query deadline. A pending query for one gauge no longer delays the other gauge, which keeps updating on the normal cadence.
