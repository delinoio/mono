---
"@apps/ownsand": patch
---

Reject an empty or malformed organization ID in the console mock API with `invalid_argument`, like the control plane, instead of `not_found`.
