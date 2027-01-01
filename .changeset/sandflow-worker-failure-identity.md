---
"@servers/sandflow-api": patch
---

Log the failure stage and the selected run or workflow ID in `sandflow_worker_failed` events from the SandFlow worker, distinguishing timeouts, and forward the stage through the API log bridge.
