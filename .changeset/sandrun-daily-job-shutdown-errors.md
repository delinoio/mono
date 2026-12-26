---
"@servers/sandrun-api": patch
---

Log a daily job failure that happens during a shutdown, also when the job joins it with the shutdown's cancellation. Before, the service did not log that failure.
