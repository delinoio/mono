---
"ownsand-cli": patch
"sandrun-cli": patch
---

Enforce the 30-second credential lock deadline in OwnSand and SandRun. After contention, a retry that acquires the lock at or after the deadline releases it and reports a timeout before the command can change credentials.
