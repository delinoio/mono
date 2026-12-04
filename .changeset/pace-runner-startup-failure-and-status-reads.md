---
"sandrun-api": patch
---

Wait one poll interval after a rejected runner startup failure write, and bound each status read of a creating runner by its per-call limit instead of the whole remaining startup time.
