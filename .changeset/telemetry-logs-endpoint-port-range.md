---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Fall back to the generic OTLP endpoint when the logs endpoint override has an explicit port outside 1-65535.
