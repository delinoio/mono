---
"sandrun-api": patch
---

Hand a pending agent admission to recovery when PostgreSQL no longer retains its transaction status. Before, the poller kept the local entry for the whole lease and deferred recovery of the durable pending row.
