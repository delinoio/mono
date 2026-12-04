---
"ownsand-agent": patch
---

Report the control-plane connection as connected only after the first channel response, so a pending or rejected stream keeps the status disconnected and leaves the last connection time unchanged.
