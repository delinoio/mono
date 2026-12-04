---
"sandrun-api": patch
---

Check the exact worker binding before retrying an unconfirmed agent claim release, so a retry cannot release a later assignment of the same vendor entry.
