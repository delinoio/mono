---
"sandrun-api": patch
---

Return a route assembly error from startup when an extension mounts a reserved or conflicting route, such as `GET /healthz`. Before, the server panicked while it built the HTTP handler.
