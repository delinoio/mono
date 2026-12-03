---
"sandrun-api": patch
---

Reserve the exec ID of a GitHub runner program before it starts. A successor can follow the original exec after the first holder stops, even when the `in_progress` webhook already moved the runner to `BUSY`, and the program starts once.
