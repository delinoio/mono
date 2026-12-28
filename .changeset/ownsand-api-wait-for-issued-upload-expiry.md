---
"@servers/ownsand-api": patch
---

Keep the final R2 clean-up sweep behind the latest issued upload URL expiry, also when the clock that records the clean-up job is earlier than the clock that signed the URLs.
