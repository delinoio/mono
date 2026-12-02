---
"sandrun-api": patch
---

Return `unavailable` when the GitHub label cleanup budget expires while a runner profile create or rename caller is still waiting. Caller cancellation and deadlines keep their own codes.
