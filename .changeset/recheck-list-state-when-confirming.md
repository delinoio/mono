---
"ownsand-console": patch
---

The API key revoke, enrollment token revoke and ownership transfer confirmations now read the current list cache when the user confirms. A list error or roster change that reaches the cache before React renders the open dialog no longer lets a stale confirmation send its request. A terminal list error, or a transfer target that the roster no longer lists as an eligible member, closes the confirmation without a request and discards the selection. A transient error still lets the confirmation submit.
