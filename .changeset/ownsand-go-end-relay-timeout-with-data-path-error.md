---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

End an operation with a data path error that wraps the last failure when the recovery window ends on a local relay timeout and the caller context is still live, instead of a bare Connect error.
