---
"sandrun-api": patch
---

Normalize `DATABASE_URL` and `DIRECT_DATABASE_URL` the same way in the server and in `ownsand-rollback`, so the helper connects to the same database target as the running service. The helper no longer trims Unicode white space such as U+00A0 that the server keeps.
