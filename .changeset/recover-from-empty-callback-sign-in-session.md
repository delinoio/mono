---
"@apps/delino-accounts": patch
---

Show the sign-in recovery on `/callback` when the stored Logto sign-in session is an empty string, and clear the pending invitation token. The callback previously treated it as no sign-in in progress and continued to billing.
