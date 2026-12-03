---
"ownsand-agent": patch
---

Cancel an unpublished snapshot capture when the maximum TTL of its sandbox expires, so the capture publishes no ready snapshot and teardown proceeds once the runtime call returns.
