---
"ownsand-agent": patch
---

Restrict the Windows guest helper's Hyper-V socket to connections from the VM host.

An agent update leaves the guest helper in existing base images, sandboxes, and snapshots in place. Rebuild the Windows base image with the updated helper using `ownsand-agent image build --os windows --guest-binary <helper-path> --iso <iso-path>`. Create replacement sandboxes from the rebuilt image and take new snapshots of those sandboxes.
