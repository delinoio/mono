---
"ownsand-agent": patch
---

Close Hyper-V create admission before the agent waits for the network policy filter worker to exit, so a create admitted during shutdown fails before VM setup.
