---
"ownsand-api": patch
---

Return the caller's deadline or cancellation error when a pause or resume request ends while its command waits for queue space on the agent channel. The channel stays open, and a closed channel still returns the unavailable error.
