---
"@servers/ownsand-api": patch
---

Stop logging a janitor job failure for the error a job returns because the worker context ended, and do not read the control cursor after cancellation.
