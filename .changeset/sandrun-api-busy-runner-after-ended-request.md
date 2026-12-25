---
"@servers/sandrun-api": patch
---

Mark a GitHub runner busy when its job start event arrives after the request ended, so the runner does not count as idle capacity for other queued jobs.
