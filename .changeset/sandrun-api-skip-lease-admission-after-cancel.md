---
"sandrun-api": patch
---

Skip the lease worker when a termination signal cancels startup after the last listener check and before the worker is admitted. SandRun now checks the startup context before it launches the worker and again before the first lease acquisition, so a canceled startup no longer starts an acquisition. Admitted workers still stop before the HTTP drain.
