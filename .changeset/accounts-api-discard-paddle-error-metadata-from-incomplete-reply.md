---
"@servers/accounts-api": patch
---

Discard the Paddle error type, code and request ID when a non-2xx reply is over the size cap or does not decode as JSON, so a truncated body never produces error metadata.
