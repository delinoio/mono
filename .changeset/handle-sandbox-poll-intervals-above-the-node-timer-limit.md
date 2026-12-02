---
"ownsand-sdk": patch
---

Keep sandbox poll intervals above the Node timer limit instead of wrapping them to the minimum delay, and reject a non-finite or negative `pollMs` before the first poll.
