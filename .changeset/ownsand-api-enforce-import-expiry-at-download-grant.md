---
"@servers/ownsand-api": patch
---

Check the import assignment again when a snapshot download grant is queued for an agent, so an import whose wait expired while the grant waited for room in a full outbound queue gets a `failed_precondition` grant without URLs instead of the signed URLs.
