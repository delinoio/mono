---
"ownsand-api": patch
---

Admit each deferred sandbox and snapshot delete only while the captured lease period still holds the confirmed lease, so no delete is enqueued after the lease deadline before the loss callback runs.
