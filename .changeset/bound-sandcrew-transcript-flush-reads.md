---
"@servers/sandcrew-api": patch
---

Read only one transcript chunk from PostgreSQL per flush attempt so large backlogs transfer fewer bytes while the session is locked.
