---
"sandrun-sdk": patch
---

Apply backoff after short clean exec stream ends without command progress. Continue immediately after a clean end if the stream made progress or stayed open for at least two minutes after its first keepalive or replayed start.
