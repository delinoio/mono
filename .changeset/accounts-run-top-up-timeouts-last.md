---
"@servers/accounts-api": patch
---

Run top-up timeouts after the other billing tasks so slow Polar order lookups cannot make the worker skip credit expiry, organization suspensions or other maintenance in the same pass.
