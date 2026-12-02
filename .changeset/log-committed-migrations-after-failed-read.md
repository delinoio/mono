---
"accounts-api": patch
---

Log each migration that committed before a failed final version read, so the startup log keeps the applied versions. The startup error is unchanged.
