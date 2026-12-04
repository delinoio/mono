---
"sandrun-api": patch
"sandrun-console": patch
"@delino/sandrun-protos": patch
---

Cancel a queued request only when its start-attempt count still matches the count that the user confirmed. A stale confirmation of an earlier attempt no longer cancels a request that returned to the queue.
