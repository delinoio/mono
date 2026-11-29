---
"sandrun-api": patch
---

End a queue watch with an error if SandRun cannot read GitHub job details. A reconnect can deliver the complete request after the read recovers.
