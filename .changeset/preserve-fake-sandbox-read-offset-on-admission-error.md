---
"@servers/sandrun-api": patch
---

Keep the requested read offset in the OwnSand test fake when it rejects a file read before the sandbox runs, so a resumed read no longer sees the offset rewind to zero.
