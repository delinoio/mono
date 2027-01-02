---
"@apps/accounts": patch
---

Treat Profile and Preferences responses that omit their profile or preferences record as incomplete reads and offer a retry instead of a form that could save replacement defaults.
