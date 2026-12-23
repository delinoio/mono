---
"@servers/sandrun-api": patch
---

Defer warm runner reclamation for the dispatcher pass when a profile priority cannot be read, so that a temporary read error no longer makes SandRun delete a higher priority warm runner first.
