---
"ownsand-api": patch
---

Keep the snapshot export owner device in step with the current attempt when an earlier application release claims the export. A rollback followed by a re-upgrade no longer leaves an export stuck in `EXPORTING`.
