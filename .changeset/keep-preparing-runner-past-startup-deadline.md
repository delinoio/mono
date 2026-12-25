---
"@servers/sandrun-api": patch
---

Apply the cold runner startup deadline only to a `CREATING` runner and a bound `WARM` runner, so a temporary `UNREACHABLE` status after the creation deadline no longer fails a `PREPARING` runner.
