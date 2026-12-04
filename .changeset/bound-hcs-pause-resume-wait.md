---
"ownsand-agent": patch
---

End the Hyper-V pause and resume wait at the deadline of the command context, so the undo of a failed record update no longer waits for the default HCS operation timeout.
