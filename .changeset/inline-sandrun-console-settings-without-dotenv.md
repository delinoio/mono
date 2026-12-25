---
"@apps/sandrun": patch
---

Inline the explicit public API origin and Logto settings into the console bundle when Rsbuild runs with `--no-env`, so validated settings no longer fall back to the defaults.
