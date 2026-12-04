---
"sandrun-api": patch
---

Delete the sandbox of a runner whose bound request retention already purged when OwnSand unlink, organization deletion or another runner deletion runs. Teardown no longer mistakes the missing request for a missing runner and skips the sandbox.
