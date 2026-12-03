---
"sandrun-api": patch
---

End a `WatchQueue` stream with an OK status at its rotation deadline without starting another event write, so a batch that spans the deadline no longer keeps sending until the write deadline.
