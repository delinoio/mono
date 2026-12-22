---
"@apps/delino-accounts": patch
---

Keep the session and offer a retry when the identity provider answers a token
refresh with HTTP 408. Before, Accounts asked the user to sign in again.
