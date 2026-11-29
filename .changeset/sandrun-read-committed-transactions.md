---
"sandrun-api": patch
---

Keep concurrent admissions for the same request working when PostgreSQL defaults to Repeatable Read. Use Read Committed for ordinary SandRun transactions.
