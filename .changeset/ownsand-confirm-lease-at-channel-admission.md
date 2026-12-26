---
"@servers/ownsand-api": patch
---

Confirm the instance lease in the database before an agent channel is admitted. An instance that resumes after a host suspend no longer accepts channels after its lease expired or moved to another instance.
