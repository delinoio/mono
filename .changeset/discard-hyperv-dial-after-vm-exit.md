---
"ownsand-agent": patch
---

The Windows Hyper-V runtime now closes a guest connection and returns a VM-stopped error when it already knows that the VM exited as the dial completes.
