---
"@servers/ownsand-api": patch
---

Wake the lease expiry watcher when the instance acquires the lease, so that a new ownership period with little time left ends at its confirmed deadline instead of after the watcher's current poll sleep.
