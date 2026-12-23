---
"@servers/ownsand-api": patch
---

Retry the settlement of an automatic resume result after a transient database error, so that a result that the agent sends once does not leave the resume pending.
