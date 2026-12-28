---
"ownsand-agent": patch
---

The guest helper on Windows guests now accepts Hyper-V socket connections only from the VM host. A process inside the guest can no longer connect to the helper and run commands or access files as LocalSystem. Rebuild existing Windows base images to get the new helper.
