---
"sandrun-api": patch
---

Trim only ASCII white space around `CORS_ORIGINS` entries. The server now rejects an entry that has U+00A0 or other Unicode white space, and the error names `CORS_ORIGINS`.
