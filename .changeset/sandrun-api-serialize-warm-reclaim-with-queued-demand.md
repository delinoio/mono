---
"@servers/sandrun-api": patch
---

Make warm reclaim decide again under the profile and pool locks and keep the pool lock through its bounded GitHub removal call, so a job that queues after the first demand check cannot lose its runner, and finish deleting a runner whose removal GitHub already confirmed.
