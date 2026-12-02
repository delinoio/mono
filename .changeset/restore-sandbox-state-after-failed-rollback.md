---
"ownsand-agent": patch
---

Restore a sandbox VM to its recorded state on the next manager tick after a failed pause or resume whose record write and inverse runtime move both failed. Before, the VM stayed in the opposite state until another command reached the runtime.
