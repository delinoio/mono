---
"ownsand-agent": patch
---

Restore the Windows image build staging disk ACL when HCS rejects the build VM creation, so a rejected attempt with a duplicate compute-system ID leaves no new Hyper-V worker access entry.
