---
"ownsand-api": patch
---

Give the billing unlink after an organization transfer or deletion a 10-second budget, including database waits. Cancel the attempt when the public HTTP drain ends. The committed organization change still succeeds, and the lease holder retries any pending unlink.
