---
"sandrun-api": patch
---

Mark a runner `BUSY` as soon as its agent session is confirmed, without waiting for the lookups of later requests in the same agent integration. A stalled or failed later lookup no longer delays the earlier transition.
