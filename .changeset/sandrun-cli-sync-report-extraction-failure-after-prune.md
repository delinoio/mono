---
"sandrun-cli": patch
---

Report the real error when the guest archive extraction fails after a sync pruned stale directories, such as `No space left on device`, instead of misleading retained-data guidance. Created-file recovery also no longer deletes a file at or below a skipped root or counts it as deleted.
