---
"ownsand-agent": patch
---

Expire the agent's record of a read or write operation on time when retries receive `not_found`, so an expired operation ID never creates a new snapshot or temporary file or rewrites a target.
