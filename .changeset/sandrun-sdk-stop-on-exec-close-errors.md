---
"sandrun-sdk": patch
---

Propagate stream close errors when a caller stops exec iteration early with `return()` or a `for await` break. End iteration without retrying.
