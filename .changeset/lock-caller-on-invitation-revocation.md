---
"@servers/ownsand-api": patch
---

Make `RevokeInvitation` lock the caller's membership and read the caller's role again before it revokes an invitation. A removal or demotion of the caller that commits first now rejects the revocation with `not_found` or `permission_denied` and leaves the invitation and its audit events unchanged.
