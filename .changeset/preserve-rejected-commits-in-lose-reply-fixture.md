---
---

Keep a rejected `COMMIT` visible to the client in the pooled `CommitFaultLoseReply` test fixture. The fixture drops only a reply that confirms the commit and passes a rejection (an `ErrorResponse` or the tag `ROLLBACK`) through unchanged. No released behavior changes.
