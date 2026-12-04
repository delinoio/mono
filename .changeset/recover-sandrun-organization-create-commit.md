---
"sandrun-api": patch
---

Return the created organization when the COMMIT reply of `CreateOrganization` is lost after PostgreSQL committed, and report a retryable failure when the lookup proves that nothing was created, so a client retry no longer creates a duplicate organization.
