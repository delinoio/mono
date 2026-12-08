---
"sandrun-cli": patch
---

Reserve the destination of a download before it creates missing parent or staging directories, and keep the reservation through installation, rollback and staging cleanup, so a concurrent download of an ancestor cannot rename the tree under it and fail with `ENOENT`.
