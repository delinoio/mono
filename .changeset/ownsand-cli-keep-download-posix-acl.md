---
"ownsand-cli": patch
---

Keep the POSIX access ACL of a replaced file when `file read --to` replaces an existing regular file on Linux, and fail without touching the original when the CLI cannot copy the ACL.
