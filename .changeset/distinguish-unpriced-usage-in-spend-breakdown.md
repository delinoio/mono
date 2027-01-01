---
"@apps/gateway": patch
"delino-gateway": patch
---

Distinguish unpriced usage from confirmed free usage in the Usage spend breakdown. Mark a group with only `unknown` basis requests as **Unpriced**, mark a group that mixes unpriced and priced requests as partial, and mark **Total spend** partial with an unpriced request count.
