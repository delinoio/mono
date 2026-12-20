---
"@servers/sandrun-api": patch
---

Start the organization deletion intent transaction at read committed, so a database or role default of repeatable read no longer makes an overlapping deletion fail with a serialization error instead of the failed-precondition result.
