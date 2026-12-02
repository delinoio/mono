---
"sandrun-sdk": patch
---

Capture the list request at the first `next()` of a pagination iterator so later edits to the request do not change the fields of later pages.
