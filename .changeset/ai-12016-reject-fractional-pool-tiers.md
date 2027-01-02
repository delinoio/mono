---
"@apps/gateway": patch
"delino-gateway": patch
---

Reject pool member tiers that are not whole numbers from 0 to 100 before saving, including tiny fractions such as `1e-400` that convert to zero.
