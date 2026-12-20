---
"@servers/ownsand-api": patch
---

Acknowledge the usage rows before a rejected report only when accounts-api names the balance lower bound as the rejection reason; an unspecified or unrecognized reason now retries the whole batch with the original error and acknowledges nothing.
