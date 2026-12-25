---
"@apps/ownsand": patch
---

Reject an empty or malformed `source.snapshot_id` or `source.template_id` in the mock `CreateSandbox` with `invalid_argument` before the idempotency replay lookup and the source lookup, like the control plane.
