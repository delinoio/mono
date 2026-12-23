---
"ownsand-agent": patch
---

Keep a snapshot directory when its record entry exists but cannot be read, such as a dangling symbolic link. Startup now fails with a load error instead of removing the snapshot content as an incomplete snapshot. A directory with no record entry is still removed.
