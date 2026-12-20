---
"@servers/ownsand-api": patch
---

Cancel the name lookups and dials of the database pools that are still running when a failed startup or a shutdown closes them, so a stalled resolver or database endpoint no longer holds the process for the connect timeout.
