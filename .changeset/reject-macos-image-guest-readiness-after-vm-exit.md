---
"ownsand-agent": patch
---

Reject a macOS image guest readiness reply when the first-boot VM has already exited. Before, a reply that reached the builder together with the VM exit could start the provisioning commands on a stopped VM. The build now fails with the existing "the guest stopped during its first boot" error and runs no provisioning command.
