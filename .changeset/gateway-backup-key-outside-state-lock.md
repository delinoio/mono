---
"delino-gateway": patch
---

Derive backup archive keys outside the installation write lock, so that `backup.create` and `backup.restore` no longer delay other changes. The archive format does not change.
