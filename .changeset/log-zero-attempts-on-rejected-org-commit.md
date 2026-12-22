---
"@servers/ownsand-api": patch
---

Log `attempts: 0` in the `organization_mutation_commit_recovery` record when PostgreSQL rejected the COMMIT of a DeleteOrganization or TransferOwnership transaction, so that a consumer can tell zero audit reads from a missing value.
