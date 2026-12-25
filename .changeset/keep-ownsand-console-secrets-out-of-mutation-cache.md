---
"@apps/ownsand": patch
---

Keep the API key, enrollment token and invitation secrets out of the console's shared mutation cache, so a secret exists only in the one-time display that requested it.
