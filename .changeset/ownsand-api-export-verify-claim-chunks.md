---
"ownsand-api": patch
---

Claim export verification rows in chunks of 5 so the shared lease row lock is held for a bounded time and a lease renewal is no longer starved by a full batch.
