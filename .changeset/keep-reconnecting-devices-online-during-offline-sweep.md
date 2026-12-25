---
"@servers/ownsand-api": patch
---

Keep a device `ONLINE` when its agent channel registers while the offline sweep writes. The sweep now holds the device fences from the final channel snapshot to the end of its update and sets a device back to `ONLINE` when a registration waits for it, so the device does not report `OFFLINE`, and its sandboxes do not report `UNREACHABLE`, because of that sweep.
