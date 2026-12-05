---
"ownsand-agent": patch
---

Abort a snapshot capture that finishes at or after the maximum expiry of its sandbox, so that no `READY` snapshot is published and its content is removed even when no tick ran or the idle teardown had begun.
