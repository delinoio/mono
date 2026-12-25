---
"@servers/ownsand-api": patch
---

Return the invitation and its one-time secret from `CreateInvitation` when the database commits the creation but the commit reply is lost. The handler now confirms the commit outcome of the attempt before it reports an error, so the caller no longer needs to revoke a stranded invitation and create another.
