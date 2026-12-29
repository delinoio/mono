---
"@servers/ownsand-api": patch
---

Release the database connection before deleting snapshot data from R2. Retry interrupted sweeps after the claim expires and continue large sweeps across worker passes.
