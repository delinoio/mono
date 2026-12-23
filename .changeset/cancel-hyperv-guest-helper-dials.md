---
"ownsand-agent": patch
---

Cancel a pending Hyper-V connect to the guest helper on Windows hosts when the caller cancels, the dial times out, the VM exits or the image build VM closes. The native socket and operation are released before the dial returns.
