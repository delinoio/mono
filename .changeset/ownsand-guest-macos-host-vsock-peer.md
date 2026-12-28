---
"ownsand-agent": patch
---

The guest helper on macOS guests now accepts vsock connections only from the VM host. A process inside the guest can no longer connect to the helper and run commands or access files as root. Rebuild existing macOS base images to get the new helper.
