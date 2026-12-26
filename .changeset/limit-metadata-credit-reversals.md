---
"@servers/accounts-api": patch
---

A refund or chargeback of a payment that matched a billing account only through checkout metadata now removes only the unused credit of that payment. It no longer takes other credit and no longer creates debt.
