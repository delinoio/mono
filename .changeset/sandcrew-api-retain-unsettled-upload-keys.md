---
"@servers/sandcrew-api": patch
---

Keep deleting the object key of an upload with an unknown outcome, so that a late R2 write cannot leave transcript data untracked.
