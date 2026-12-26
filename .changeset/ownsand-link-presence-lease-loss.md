---
"@servers/ownsand-api": patch
---

Fix the billing link presence scan so that it no longer skips an organization
when the instance loses the lease before the lookup of that organization.
