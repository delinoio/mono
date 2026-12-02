---
"ownsand-api": patch
---

Order the lease release after an acquisition that is still settling in the database, so a draining instance leaves no lease row that blocks its replacement.
