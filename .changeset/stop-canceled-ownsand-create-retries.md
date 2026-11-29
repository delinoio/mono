---
"ownsand-agent": patch
---

Stop retrying the running-state write when sandbox creation is canceled. Clean up the VM and report a failed create if the create still owns teardown.
