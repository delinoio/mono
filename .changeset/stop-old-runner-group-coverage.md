---
"sandrun-api": patch
---

Stop a waiting GitHub runner that registered under the former runner group from covering queued jobs after the installation's runner group changes, so the dispatcher starts a runner in the new group.
