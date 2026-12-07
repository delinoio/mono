---
"ownsand-agent": patch
---

Cancel a pending Hyper-V tunnel dial when the caller context ends, the dial timeout passes or the VM exits, and close its socket before the dial returns.
