---
"@apps/delino-accounts": patch
---

Do not send a top-up retry whose access-token refresh ends after the retry window, so a late retry cannot start a second charge.
