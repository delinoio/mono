---
"sandrun-api": patch
---

End a queued request with `EXPIRED` and `MAX_QUEUE_WAIT` when GitHub reports that its job started at or after the queue deadline, even if the `in_progress` event is processed before the expiry sweep. The runner that serves the job still changes to `BUSY` and is cleaned up as usual. A job that started before the deadline is unchanged.
