---
"ownsand-agent": patch
---

Retry the cleanup of a failed sandbox create on the next housekeeping tick when the VM has exited while its runtime delete failed, so the sandbox reaches FAILED with the create-failed reason without waiting for a TTL.
