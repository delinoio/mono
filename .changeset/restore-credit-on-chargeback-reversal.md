---
"accounts-api": patch
"@delino/accounts-protos": patch
---

Restore the credit that a chargeback removed when Paddle decides the dispute for the seller. A `chargeback_reverse` adjustment writes a `CHARGEBACK_REVERSAL` ledger entry, which `LedgerEntryKind` exposes. A reversal event that an instance of the previous release receives during the rollout is recorded as ignored and Paddle does not redeliver it, so check the Paddle webhook log for reversal events in that window.
