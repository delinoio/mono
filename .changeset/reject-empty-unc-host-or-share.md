---
"delino-cli": patch
"@servers/ownsand-api": patch
"ownsand-agent": patch
---

Reject a Windows root device UNC path with an empty host or share, such as `\??\UNC\server\\`, as `invalid_argument` before a file read or write reaches the guest.
