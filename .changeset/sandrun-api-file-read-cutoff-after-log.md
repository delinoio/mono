---
"@servers/sandrun-api": patch
---

Recheck the relay cutoff after the file read completion log so a read whose log returns after the cutoff closes with OK and no end message, and the client resumes with the same read ID.
