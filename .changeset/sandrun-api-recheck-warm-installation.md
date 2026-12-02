---
"sandrun-api": patch
---

Recheck that the GitHub installation is still active, under a row lock, before reserving a warm runner, so unlink and suspension no longer race with warm reservation.
