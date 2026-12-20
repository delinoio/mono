---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Stop the error report client when its shutdown flush times out or is canceled, so the SDK releases its workers, and return when the shutdown deadline passes.
