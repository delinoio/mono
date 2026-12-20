---
"@servers/accounts-api": patch
---

Read the clock again after the Paddle cancellation when a billing account is deleted, so credit that becomes due while the cancellation is in flight expires with its own entry and log instead of counting as forfeited.
