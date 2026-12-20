---
"ownsand-agent": patch
---

Retire a guest write with "write staging file is gone" when its staging directory became a regular file, instead of keeping the write active with a file system error.
