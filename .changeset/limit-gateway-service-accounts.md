---
"delino-gateway": minor
---

Give a program a narrow management token. `service.create` accepts an optional `ExpiresAt` of at most 365 days and a workspace ID in `Scope`. An expired token stops working, and `identity.list` shows the expiry.
