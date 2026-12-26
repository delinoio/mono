---
"sandrun-cli": patch
---

After its input ends, `sandrun mcp` now measures a stalled response write with the monotonic clock. A system clock change no longer cuts off a response that is still making progress, and no longer keeps a blocked response open longer than the stall interval.
