---
"ownsand-agent": patch
---

On Windows, a status read in progress no longer blocks the deletion of the status report, so it cannot interrupt the local cleanup of a device removal or `reset`.
