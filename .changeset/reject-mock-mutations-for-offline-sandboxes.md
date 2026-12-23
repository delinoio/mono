---
"@apps/ownsand": patch
---

The OwnSand mock now rejects pause, resume and snapshot requests for a sandbox on a device that is not online. It returns `unavailable` and changes nothing, like the control plane.
