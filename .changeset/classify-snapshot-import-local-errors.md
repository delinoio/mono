---
"ownsand-agent": patch
---

Report a local filesystem failure during a snapshot import as `RESOURCE_EXHAUSTED` (full disk) or `INTERNAL` instead of `DATA_LOSS`. Size and hash mismatches keep `DATA_LOSS`.
