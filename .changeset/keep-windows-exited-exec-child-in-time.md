---
"ownsand-agent": patch
---

On Windows guests, a command whose direct child already ended before its timeout keeps its exit code and is no longer reported as timed out, even when the timeout fires before the helper has reaped the child. The fix requires a guest image with the updated helper.
