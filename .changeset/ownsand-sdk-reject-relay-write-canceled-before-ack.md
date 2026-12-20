---
"ownsand-sdk": patch
---

Reject a relay write that the caller aborted while the attempt timer was stopping, instead of resolving it when the final acknowledgement is consumed.
