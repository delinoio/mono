---
"ownsand-agent": patch
---

Classify each live sandbox at startup with the time after its own cleanup, so a TTL that passes during an earlier cleanup ends the sandbox with its TTL reason and not LOST_ON_DEVICE.
