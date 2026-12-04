---
"ownsand-api": patch
---

Keep the caller's membership locked until commit when an admin or owner changes another member's role or removes another member. A concurrent demotion or removal of the caller now rejects the change instead of committing with a stale role.
