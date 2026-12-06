---
"ownsand-agent": patch
---

`ownsand-guest` now removes the canonical write record when the directory sync of a first write intent fails, so the same write ID retries successfully after the sync recovers. If the record cannot be removed, a record-only cleanup entry stays registered and a later sweep removes the record. The caller still gets the original sync error.
