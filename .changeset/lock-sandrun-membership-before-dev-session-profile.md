---
"@servers/sandrun-api": patch
---

Fix a database deadlock that could return `internal` when an owner or admin created a dev session while they updated or deleted its runner profile.
