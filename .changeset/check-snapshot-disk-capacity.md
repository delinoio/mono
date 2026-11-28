---
"ownsand-agent": patch
---

Reject snapshot and template restores that request less disk space than the snapshot disk requires. Retry with an allocation that covers the disk's actual capacity.
