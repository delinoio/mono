---
"ownsand-agent": patch
---

The Windows guest helper explicitly releases the state directory lock on shutdown or failed startup. A replacement in the same process can acquire the lock immediately after release.
