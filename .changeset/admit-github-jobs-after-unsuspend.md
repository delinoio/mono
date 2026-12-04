---
"sandrun-api": patch
---

Decide from the locked installation state whether a GitHub `workflow_job` delivery is admitted. A queued job that arrives while a verified unsuspend commits now creates its request instead of being ignored.
