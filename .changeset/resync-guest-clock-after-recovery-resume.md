---
"ownsand-agent": patch
---

Synchronize the guest clock once after a successful recovery resume, so a sandbox that housekeeping or a failed move rollback resumes gets the current host time. A failed resume or a recovery pause makes no clock call, and a clock failure only logs a warning.
