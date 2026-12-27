---
"@servers/sandrun-api": patch
---

Organization deletion no longer fails with an internal error when the database default isolation level is `REPEATABLE READ` and another change commits to the organization or a runner while the deletion waits for it.
