---
"@servers/ownsand-api": patch
---

`AuthorizeRelay` no longer returns a relay grant of a replaced agent channel. A retry after a channel replacement gets a new grant on the current channel, or fails with `unavailable`.
