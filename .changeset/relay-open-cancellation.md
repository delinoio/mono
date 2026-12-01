---
"ownsand-api": patch
---

Honor caller cancellation before queueing a relay stream open. Release the reserved capacity so the next open can proceed.
