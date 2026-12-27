---
"@servers/ownsand-api": patch
---

In shared mode, end open relay calls of a revoked grant at once with `unavailable` and reason `REVOKED`, instead of leaving them open or ending them late with another status.
