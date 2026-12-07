---
"sandrun-console": patch
---

Refetch the Dev Sessions list after the API rejects a request cancellation because the request left the queue, so returning to Dev Sessions within the stale time shows the new state of its dev session.
