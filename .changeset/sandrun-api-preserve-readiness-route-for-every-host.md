---
"@servers/sandrun-api": patch
---

Keep the built-in `GET /healthz` readiness route for every host. App construction now fails with an error that names the pattern when an extension route, such as `GET example.com/healthz` or `example.com/`, would take precedence over the readiness route for a host. Unrelated host-qualified routes still register.
