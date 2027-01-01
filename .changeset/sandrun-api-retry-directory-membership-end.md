---
"@servers/sandrun-api": patch
---

Retry shared-directory membership cleanup when a dev session starts during the request, and return unavailable when the retries run out.
