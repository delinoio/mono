---
"ownsand-agent": patch
---

Update `status.json` on each failed device removal attempt, so that an enrolled device that retries its local clean-up after restarts does not report a stale status.
