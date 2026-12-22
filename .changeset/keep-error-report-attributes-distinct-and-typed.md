---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Keep every log attribute in error reports. Attributes whose names contain a dot no longer overwrite grouped attributes: the report key now writes such a dot as `\.` and a backslash as `\\`.
