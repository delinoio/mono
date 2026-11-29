---
"ownsand-api": patch
---

OwnSand continues polling billing statuses after cleanup takes over an expired billing link attempt. A failed unlink stays scheduled for retry, and a late reply cannot restore the link.
