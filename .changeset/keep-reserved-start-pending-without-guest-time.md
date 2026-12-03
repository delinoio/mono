---
"sandrun-api": patch
---

Keep a reserved Cursor or Devin program start pending when the initial exec reports a start without a guest start time. The pending follower promotes the same exec ID after a timestamped start, and no second program starts.
