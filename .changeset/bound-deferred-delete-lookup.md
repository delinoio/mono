---
"ownsand-api": patch
---

Bound each sandbox lookup of a delete event on the control event worker, so a stalled lookup retries instead of blocking other deferred deletes and events.
