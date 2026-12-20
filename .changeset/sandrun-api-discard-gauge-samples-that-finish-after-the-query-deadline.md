---
"@servers/sandrun-api": patch
---

Discard a work gauge sample whose query finishes after its own deadline and keep the last complete counts, instead of publishing the stale sample.
