---
"@servers/sandcrew-api": patch
---

When `SANDCREW_SECRET_KEYS` has an invalid entry, the startup error now names the position of that entry and the kind of problem, without any part of the entry.
