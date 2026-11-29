---
"sandrun-api": patch
---

Clear the matching organization deletion intent when the initial transaction returns an error. This lets the owner transfer ownership after a lost commit response.
