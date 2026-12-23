---
"@apps/ownsand": patch
---

Make the mock billing link return `invalid_argument` for an empty or malformed billing account ID and `permission_denied` for an account that the caller only views, like the control plane.
