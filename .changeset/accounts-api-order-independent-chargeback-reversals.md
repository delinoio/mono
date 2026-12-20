---
"@servers/accounts-api": patch
---

Account chargebacks and their reversals the same way in every delivery order: a reversal restores only credit that chargebacks removed and waits for its chargeback instead of restoring an unrelated refund, and a later chargeback that the cap held back while an earlier one still held the credit is removed once the reversal frees it. The change adds nullable columns and indexes in migration 00019.
