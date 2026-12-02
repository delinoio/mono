---
"accounts-api": patch
---

Billing account renames now read their time after the billing account lock, so a rename that waited for an earlier invitation, member or deletion change stores an audit time and an account update time that follow it. The account update time equals the rename audit event time. A request with the current name still writes nothing.
