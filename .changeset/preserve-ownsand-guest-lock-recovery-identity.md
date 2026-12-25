---
"ownsand-agent": patch
---

Change the mode of a leftover listener lock sidecar only on the file that the Linux guest helper verified. The recovery of a `unix://` listener lock now opens the sidecar once, checks its type and owner on that descriptor, and changes the mode through the descriptor. A path that changes during the repair no longer receives the mode change, and the entry stays unchanged when the identity cannot be confirmed.
