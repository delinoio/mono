---
"@servers/ownsand-api": patch
---

Check the alphabet and the decoded length of an API key, enrollment token, invitation secret and device session credential before hashing it or looking it up, so a value with embedded line separators or non-canonical trailing bits is rejected without a database lookup.
