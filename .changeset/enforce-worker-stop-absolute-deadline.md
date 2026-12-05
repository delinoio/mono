---
'ownsand-agent': patch
---

Fail a process runtime pause when the worker stop confirmation finishes after its deadline, even if the context timer has not yet published the cancellation, so the pause rolls back instead of publishing `PAUSED`.
