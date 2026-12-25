---
"@servers/sandrun-api": patch
---

Count the lifetime of a Claude Code work order from the start of the spawn-runner hook, not from the insert of the request. A work order whose lease ended while the request waited in the hook or in admission now ends with `EXPIRED` and `MAX_QUEUE_WAIT` before any runner receives it. The hook now sends the time that it ran as `hook_elapsed_ms`.
