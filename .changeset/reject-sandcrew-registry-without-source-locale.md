---
"@apps/sandcrew": patch
---

Reject a locale registry that omits its source language when Rsbuild builds or serves the push worker, so the worker cannot ship without its fallback notification catalog.
