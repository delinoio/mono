---
"ownsand-api": patch
---

Lock the device rows of an organization before organization deletion removes the first device, so a snapshot import result that arrives during the deletion no longer deadlocks with it.
