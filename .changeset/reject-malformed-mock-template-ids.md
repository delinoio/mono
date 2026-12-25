---
"@apps/ownsand": patch
---

Make the mock `DeleteTemplate` of the console return `invalid_argument` for an empty or non-UUID-v7 `template_id`, like the control plane, instead of `not_found`.
