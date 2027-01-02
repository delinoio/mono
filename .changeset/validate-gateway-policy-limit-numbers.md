---
"@apps/gateway": patch
"delino-gateway": patch
---

Reject fractional and underflowing policy limit numbers in Advanced JSON before JSON parsing can round them to safe integers, while keeping the typed JSON for correction.
