---
"@apps/gateway": patch
"delino-gateway": patch
---

Reject fractional route priorities such as `3.00000000000000001` before number conversion can round them to whole numbers, keeping the input for correction and sending no alias update.
