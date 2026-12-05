---
"ownsand-api": patch
---

Stop a billing unlink retry batch when the instance loses the lease and reacquires it in a new lease period. The batch leaves the rows that it did not reach due, so the next batch selects them.
