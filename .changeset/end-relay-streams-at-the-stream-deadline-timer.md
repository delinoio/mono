---
"ownsand-agent": patch
---

End relay streams at the grant's stream deadline with a per-grant timer and refuse outbound frames at or after the deadline, so a stream no longer admits work or keeps a blocked sender waiting until the next housekeeping sweep.
