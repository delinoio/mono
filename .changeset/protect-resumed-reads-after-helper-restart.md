---
"ownsand-agent": patch
---

The guest helper now fails a resumed file read with `aborted` when its snapshot was lost to a helper restart, instead of snapshotting the file again and returning bytes of a newer version after bytes of the older one. A new `read_id` still starts a fresh snapshot at any offset.
