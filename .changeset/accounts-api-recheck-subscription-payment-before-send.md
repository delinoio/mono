---
"@servers/accounts-api": patch
---

Recheck a subscription payment-failure notice immediately before each send, so a payment or subscription replacement that commits during the recipient eligibility read suppresses the email.
