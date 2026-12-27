---
"ownsand-agent": patch
---

Record a lost sandbox as `DELETED` with its idle or maximum TTL end reason when saving its end failed and the deadline passed before the retry. Before, it stayed `FAILED` with `LOST_ON_DEVICE`.
