---
"ownsand-agent": patch
---

Enforce the upload retention deadline in the guest helper when it admits a write continuation or an identical finish replay. An expired write now fails with `NOT_FOUND` (`write expired`) instead of refreshing its deadline or returning the cached receipt before the next sweep.
