---
"@servers/ownsand-api": patch
---

Keep the storage clean-up of a deleted or failed snapshot export scheduled until every issued upload URL expires, also when the server clock moved back after signing.
