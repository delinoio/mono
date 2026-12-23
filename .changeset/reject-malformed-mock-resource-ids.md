---
"@apps/ownsand": patch
---

The OwnSand mock now returns `invalid_argument` for an empty or malformed `sandbox_id` or `snapshot_id` when it reads or changes a sandbox or a snapshot, like the control plane. A valid ID that names no record still returns `not_found`, and either hex case of a valid ID names the same record.
