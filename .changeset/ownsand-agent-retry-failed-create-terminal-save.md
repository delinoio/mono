---
"ownsand-agent": patch
---

Retry the terminal record save of a failed create on the next tick once the runtime has stopped the VM, so a sandbox no longer stays `DELETING` until its maximum TTL when only that save failed.
