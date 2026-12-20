---
"@servers/ownsand-api": patch
---

Reject a Windows host placement for a request of the largest signed 64-bit memory with `failed_precondition`, because Hyper-V rounds it up out of range.
