---
"sandrun-api": patch
---

Clear the deletion intent of a cancelled organization deletion through its own session, so a busy connection pool no longer leaves the intent in place.
