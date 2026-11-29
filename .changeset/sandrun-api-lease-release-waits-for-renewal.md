---
"sandrun-api": patch
---

Let a lease renewal that is in flight finish (for at most 2 seconds) before a draining instance releases the lease. Before, the abandoned renewal could write the lease row again after the release, and the next instance waited up to 30 seconds for the lease.
