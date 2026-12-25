---
"sandrun-cli": patch
---

Treat a stored credential record with no values as no stored credential in `sandrun mcp`, so an unknown `transfer_status` returns the sign-in guidance instead of `not_found`.
