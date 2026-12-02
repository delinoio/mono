---
"sandrun-api": patch
---

Bound the handling of a Devin watch event by the scheduled watch rotation. A slow admission no longer delays the next list, and the next list or the queued-claim reconciliation resolves the canceled admission.
