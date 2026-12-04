---
"sandrun-api": patch
---

Abort stalled initial database pool connections when the database closes, so shutdown and `ownsand-rollback` return promptly.
