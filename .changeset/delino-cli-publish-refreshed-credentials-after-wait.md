---
"delino-cli": patch
---

Honor `delino sandrun session wait --timeout` and `delino sandrun session create --wait` deadlines while the credential store lock is held, and publish a refreshed credential from a private pending file after the command exits.
