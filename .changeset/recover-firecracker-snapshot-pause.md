---
"ownsand-agent": patch
---

Recover a running Firecracker sandbox when the temporary pause reply for a snapshot is lost. If Firecracker confirms that the sandbox remains paused after recovery, report it as paused so an explicit resume can reach the VM.
