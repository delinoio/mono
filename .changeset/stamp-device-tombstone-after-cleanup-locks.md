---
"ownsand-api": patch
---

Start the removal tombstone lifetime of a device after the removal waits for its cleanup locks, so a lock wait no longer shortens the retention after the removal commits.
