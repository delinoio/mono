---
"ownsand-api": patch
---

Return `canceled` or `deadline_exceeded`, not `unauthenticated`, when a caller's own context ends while it waits for the Logto signing key refresh.
