---
"@servers/sandrun-api": patch
---

Keep the only eligible warm GitHub runner when a job queues during a warm reclaim. An idle runner registered in a former runner group or with a former profile label no longer counts as spare capacity.
