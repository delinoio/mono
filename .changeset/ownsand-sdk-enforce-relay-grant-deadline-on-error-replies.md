---
"ownsand-sdk": patch
---

Fail an AuthorizeRelay error reply that arrives at or after the 60-second window cutoff with the documented deadline error, even when the deadline timer has not run yet.
