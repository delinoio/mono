---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Keep every log attribute in error reports, with the value that the log shows. Attributes whose names contain a dot no longer overwrite grouped attributes (the report key now writes such a dot as `\.` and a backslash as `\\`), durations, times, lists and objects keep their JSON form, and a value such as NaN no longer removes all attributes from the report.
