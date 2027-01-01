---
"@apps/gateway": patch
"delino-gateway": patch
---

Reject Usage filter times that do not exist in the browser time zone, such as a time skipped by a forward clock change, and show a localized error instead of sending a shifted bound.
