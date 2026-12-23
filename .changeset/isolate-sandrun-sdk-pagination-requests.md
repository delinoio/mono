---
"sandrun-sdk": patch
---

Give each pagination page its own copy of the captured list request, so writes by the page callback or a client interceptor do not change later pages.
