---
"@apps/console": patch
"delino-ui": patch
---

Reject a space in the fractional digits of a validated `NumberInput` draft in every locale, so a SandRun dev session limit such as `1.0 0` in English or `1,0 0` in German stays visible with a field error and sends no update.
