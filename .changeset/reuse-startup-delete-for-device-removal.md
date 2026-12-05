---
"ownsand-agent": patch
---

Device removal before the terminal acknowledgement no longer calls the runtime `Delete` a second time for a sandbox that the agent already deleted at startup. Before, a failure of that extra call deferred the removal. A failed startup `Delete` and a pending cleanup marker still retry as before.
