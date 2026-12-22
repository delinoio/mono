---
"ownsand-agent": patch
---

Sync each write record refresh before it replaces the record, so a power loss cannot leave a staging file without a cleanup record.
