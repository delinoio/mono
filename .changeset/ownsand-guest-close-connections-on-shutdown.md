---
"ownsand-agent": patch
---

`ownsand-guest` now returns promptly at shutdown when a client connected and sent no request: it closes such connections at once instead of waiting for the five-second grace. Open requests still get the full grace to finish. When the listener fails with an error other than a shutdown, `ownsand-guest` now closes its established connections before it returns the original accept error, so no request outlives the helper's cleanup.
