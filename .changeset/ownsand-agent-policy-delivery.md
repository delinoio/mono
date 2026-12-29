---
"@servers/ownsand-api": patch
---

Keep shared control events, including revocations, moving when agent update evaluation stalls or fails. The agent channel continues to handle heartbeats and relay grant acknowledgements during evaluation. A failed evaluation can retry on the same channel's next heartbeat.
