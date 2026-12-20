---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Log a classification and the HTTP status instead of the error text when a Logto JWKS fetch fails, so the record no longer contains the configured URL, its query values or the key set file path.
