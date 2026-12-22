---
"@apps/ownsand": patch
---

The OwnSand mock now rejects an empty or malformed source sandbox ID filter when it lists snapshots. It returns `invalid_argument` for `sandbox_id`, like the control plane. Omission, either hex case of a valid ID, and a valid ID that matches no snapshot return the same results as before.
