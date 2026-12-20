---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

End the peer setup deadline wait with the handle-closed error as soon as the sandbox handle closes, instead of waiting for the caller deadline.
