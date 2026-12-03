---
"ownsand-api": patch
---

Reconcile a lost COMMIT reply of organization deletion and ownership transfer against the audit event of the attempt, so a committed mutation returns success and runs its follow-up work, and a rolled back one returns the failure.
