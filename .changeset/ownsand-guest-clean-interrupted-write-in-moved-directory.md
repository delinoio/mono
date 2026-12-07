---
"ownsand-agent": patch
---

Remove the staging link of an expired file write on Linux and macOS guests even when the destination directory was renamed, and leave a replacement directory at the old path untouched.
