---
"ownsand-cli": patch
---

Report a failed local write of `sandbox exec` output with exit status 1 even when the caller cancels at the same time, instead of exiting 130 as an interrupt.
