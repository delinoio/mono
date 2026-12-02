---
"sandrun-api": patch
---

Serialize GitHub queued-request insertion with the surplus runner check so an insertion cannot commit between the locked demand read and the runner retirement.
