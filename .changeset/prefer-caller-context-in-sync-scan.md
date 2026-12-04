---
"sandrun-cli": patch
---

Return the caller's cancellation or deadline from a sync scan when it ended before a local file lookup, open or readlink failed. Sync no longer reports the file error in that case.
