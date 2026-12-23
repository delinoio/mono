---
"sandrun-sdk": patch
---

Open a raw server stream at its first read. A stream that the caller returns before the first read now sends no request, so it no longer leaves an open HTTP call.
