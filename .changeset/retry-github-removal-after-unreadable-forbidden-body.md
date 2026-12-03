---
"sandrun-api": patch
---

Keep GitHub runner registration cleanup pending when the body of a 403 answer cannot be read to the end. The sandbox stays available and the removal is retried, because the answer may be a secondary rate limit.
