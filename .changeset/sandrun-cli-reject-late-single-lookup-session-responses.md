---
"sandrun-cli": patch
---

Make `wait_session` with `wait_seconds` 0 return a `deadline_exceeded` error when its single lookup is handled at or after the effective deadline, even if the context timer has not run yet, instead of returning the stale session or lookup error.
