---
"ownsand-agent": patch
---

The Linux `ownsand-guest` init process now ends its one-second helper restart delay at the deadline even when the kernel keeps reporting exited children or interrupted waits. Before, a continuous backlog of exited orphans could postpone the helper restart indefinitely. Init still reaps every exited child, also after the delay.
