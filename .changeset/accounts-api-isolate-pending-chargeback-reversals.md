---
"@servers/accounts-api": patch
---

Store pending chargeback reversals in their own table, so a rollback to the release before chargeback reversals cannot apply a pending reversal as a debit and delete it, and keep applying reversals that the previous release stored in the pending adjustment table exactly once.
