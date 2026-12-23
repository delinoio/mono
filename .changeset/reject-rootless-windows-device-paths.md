---
"ownsand-sdk": patch
"ownsand-cli": patch
---

Reject a Windows root device path with no rooted suffix, such as `\??\foo`, as `invalid_argument` before a file read or write sends a request.
