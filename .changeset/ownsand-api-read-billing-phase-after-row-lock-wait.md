---
"@servers/ownsand-api": patch
---

Read the billing phase after the sandbox row lock wait when the scheduled billing pass records an automatic resume, so a suspension that commits during the wait no longer records a resume marker or sends a resume, even when the database session default isolation is Repeatable Read.
