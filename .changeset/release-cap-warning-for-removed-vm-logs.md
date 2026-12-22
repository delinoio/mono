---
"ownsand-agent": patch
---

Release the console cap warning entry of a VM log after the VM directory is removed (sandbox delete, or cleanup of a failed create, on Firecracker, Virtualization.framework and Hyper-V). Previously each capped log left one entry in the agent process until it restarted. A log that stays in place after a failed stop or removal keeps its entry, so a reopened file still logs the cap event once.
