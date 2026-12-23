---
"@servers/sandrun-api": patch
---

Return `deadline_exceeded` or `canceled` from `GetCapacity` when the caller's own deadline expires or the caller cancels during the OwnSand device lookup, instead of reporting OwnSand as unavailable.
