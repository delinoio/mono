---
"@apps/delino-accounts": patch
---

Keep transient access token refresh failures (network errors, timeouts, server errors and rate limits of the token endpoint) as retryable "unavailable" errors that keep the loaded data and offer "Try again", and ask for sign-in only when the session ended.
