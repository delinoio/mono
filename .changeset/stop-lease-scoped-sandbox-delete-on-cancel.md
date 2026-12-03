---
"sandrun-api": patch
---

Stop the inline sandbox deletion and registration removal of a lease-scoped task (the surplus check, retirement of an old-label runner and warm reclamation) when its lease or check ends. The runner stays `DELETING` and a successor driver retries the deletion. Request-scoped deletions still finish after the caller cancels.
