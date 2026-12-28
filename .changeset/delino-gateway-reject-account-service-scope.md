---
"delino-gateway": patch
---

Refuse a person's own account ID as the scope of a new service account, so `service.create` no longer stores a service that reaches no workspace.
