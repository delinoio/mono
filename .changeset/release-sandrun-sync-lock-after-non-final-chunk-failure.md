---
"sandrun-cli": patch
---

Release the sync lock when a sync fails before it sends the final chunk of its manifest, pending update list or created-file record, so that the next sync does not need `force`.
