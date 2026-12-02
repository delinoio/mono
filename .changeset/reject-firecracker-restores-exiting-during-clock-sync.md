---
"ownsand-agent": patch
---

Fail a Firecracker memory-state restore when the process exits while the guest clock is set, instead of returning the dead sandbox. A live restore whose clock call only fails still starts, with a warning.
