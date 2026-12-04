---
"sandrun-api": patch
---

Log every migration that a run committed, even when Goose fails to read the final schema version. The run still returns the original error.
