---
"@servers/ownsand-api": patch
---

Reject a relay `WriteFile` result that the handler processes at or after the absolute call deadline with `deadline_exceeded`, even when the call context timer has not ended the context yet, so a late result is no longer counted or answered with success.
