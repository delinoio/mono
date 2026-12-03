---
"sandrun-api": patch
---

Cancel the lease components before the `lease_lost` log record, so a blocked log sink cannot keep them running after the lease is lost.
