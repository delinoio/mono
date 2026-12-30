---
"@servers/sandrun-api": minor
---

SandRun no longer takes over OwnSand link removals without a lease. Before upgrading, drain instances and requests that predate removal leases. Use the previous release to finish any removals without a lease, then remove `RECLAIM_LEGACY_OWNSAND_REMOVALS` from the environment.
