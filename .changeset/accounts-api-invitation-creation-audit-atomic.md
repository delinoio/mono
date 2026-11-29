---
"accounts-api": patch
---

`CreateInvitation` now stores the `invitation_created` audit event in the same transaction as the invitation, before it sends the email. Before, the event was stored in a later transaction after the send, so a failing audit write after a recipient had already accepted the invitation returned `internal` for a committed membership and left no creation audit event. Now a failing audit write rolls back the invitation before any email is sent, and the server no longer revokes an invitation with `reason` `audit_failed`.

If the email send fails, `CreateInvitation` returns `unavailable` and the `invitation_created` audit event remains. The server attempts to revoke the invitation in a separate transaction. If the revocation succeeds, the server records `invitation_revoked` with `reason` `delivery_failed` after `invitation_created`. If the revocation transaction fails, the invitation stays pending. The server logs `invitation_revoke_failed` and records no `invitation_revoked` audit event.
