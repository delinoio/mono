---
"@servers/sandrun-api": patch
---

Confirm a member removal or leave whose COMMIT reply was lost by its own audit event, so a committed removal returns success and runs the membership end clean-up.
