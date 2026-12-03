---
"ownsand-api": patch
---

Return the created organization when the COMMIT reply of `CreateOrganization` is lost after PostgreSQL committed, so a client retry no longer creates a duplicate organization.
