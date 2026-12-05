---
"sandrun-api": patch
---

Stop a waiting GitHub runner that registered under the former profile label from covering queued jobs after a profile rename, so the dispatcher starts a runner with the current label even while the removal of the old runner is pending or refused.
