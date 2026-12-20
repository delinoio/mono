---
"@servers/ownsand-api": patch
---

Add migration 0028 that gives a delivery ID to control events that migration 0006 left without one when a previous-release writer committed an event while the upgrade ran under the `REPEATABLE READ` default isolation level, so the lease holder delivers them and the janitor can delete them.
