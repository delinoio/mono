---
"ownsand-agent": patch
---

Fail a sandbox create when its VM exits while the agent saves the first `RUNNING` record, instead of reporting `RUNNING` for a VM that is already gone.
