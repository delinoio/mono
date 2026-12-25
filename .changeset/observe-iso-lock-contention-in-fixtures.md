---
"ownsand-agent": patch
---

Made the portable ISO lock fixtures observe a contender at the held lock before they cancel the wait or release the holder, so a delayed contender or an uncontended attempt no longer passes the same-path and failed-dismount checks. Only test code changes; the ISO lock behavior does not change.
