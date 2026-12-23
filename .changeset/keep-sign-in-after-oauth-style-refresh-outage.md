---
"@apps/delino-accounts": patch
"@apps/ownsand": patch
"@apps/sandrun": patch
"@apps/sandcrew": patch
---

Keep the session and offer a retry when the identity provider answers a token
refresh with a JSON 429 or 5xx response. Before, the console asked the user to
sign in again.
