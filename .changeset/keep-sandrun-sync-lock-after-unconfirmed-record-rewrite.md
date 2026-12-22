---
"sandrun-cli": patch
---

Keep the sync lock, and warn, when a sync cannot confirm its rewrite of the created-file record, so that a late write cannot replace the record of a newer sync.
