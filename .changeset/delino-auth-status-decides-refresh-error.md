---
"delino-auth": patch
"@apps/console": patch
---

End the session when a token refresh fails with an HTTP status other than 429 or 5xx, even if the error body names a rate limit or a server error.
