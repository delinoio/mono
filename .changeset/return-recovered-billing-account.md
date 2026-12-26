---
"@servers/accounts-api": patch
---

Return the new billing account when the server confirms that it was saved, even if the confirming database transaction then fails to close. Before, the request failed and a retry could create a second account with the same name.
