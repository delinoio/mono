---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

End the sandbox lookup of a peer exec when the handle closes. A reply that arrives after `Close` is discarded and the exec returns the handle-closed error.
