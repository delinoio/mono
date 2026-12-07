---
"ownsand-agent": patch
---

Abort a sandbox resume with `ABORTED` and keep the prior idle deadline when the VM already exited, so the exit watcher records the lost VM instead of a `RUNNING` revision.
