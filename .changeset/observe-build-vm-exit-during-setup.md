---
"ownsand-agent": patch
---

Observe the Windows build VM exit during setup. A disconnected HCS handle no longer leaves the image build waiting for the guest helper until its deadline once HCS confirms the VM stopped.
