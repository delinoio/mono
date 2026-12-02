---
"ownsand-cli": patch
"sandrun-cli": patch
---

Stop retrying a blocked Windows credential file replace or delete once the two-second budget is used up. A retry no longer starts at or after the deadline, and each wait is capped at the time that remains.
