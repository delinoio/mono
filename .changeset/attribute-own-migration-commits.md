---
"accounts-api": patch
---

Log only the migration versions that a run committed itself when goose loses the run result. A version that a concurrent run commits afterwards is no longer logged for the first run.
