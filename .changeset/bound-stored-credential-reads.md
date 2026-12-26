---
"ownsand-cli": patch
"sandrun-cli": patch
---

On Linux and macOS, stop waiting for a slow read of the stored sign-in when the command is canceled, when its deadline expires, or after 30 seconds.
