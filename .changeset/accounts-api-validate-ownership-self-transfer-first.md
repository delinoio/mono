---
"@servers/accounts-api": patch
---

Reject an ownership transfer that names the caller with `invalid_argument` before the membership and role checks, so an admin or viewer who names themselves no longer gets `permission_denied`.
