---
"@servers/sandrun-api": patch
---

Reject an extension route that would take over `HEAD /healthz` for every host. The built-in readiness handler always answers this request.
