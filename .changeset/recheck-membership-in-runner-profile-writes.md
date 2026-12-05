---
"sandrun-api": patch
---

Recheck the caller's membership under a row lock when a runner profile is created, updated or deleted. A member who was removed or demoted at the same time can no longer write a profile. Each update retry uses the current membership.
