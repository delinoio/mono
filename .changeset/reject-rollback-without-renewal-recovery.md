---
"sandrun-api": patch
---

Label the image with `io.delino.sandrun.renewal-recovery=durable-v1` and add the `ownsand-rollback pending-renewal-recovery` probe, so the VPS rollback rejects a target without durable vendor renewal recovery while a persisted renewal marker exists.
