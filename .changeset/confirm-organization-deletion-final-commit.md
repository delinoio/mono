---
"sandrun-api": patch
---

Confirm the outcome of the final organization deletion transaction on a new session when its COMMIT reply is lost. A committed deletion now runs the after-commit steps and returns success, and an unconfirmed outcome no longer runs the abort steps.
