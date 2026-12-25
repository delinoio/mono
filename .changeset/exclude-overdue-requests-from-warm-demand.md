---
"@servers/sandrun-api": patch
---

Stop an overdue queued request from blocking warm runner creation or holding a warm runner reclamation while the expiry loop checks its source. The warm reservation recheck and the reclamation demand check now skip requests at or past their queue deadline, as the dispatcher pass already does.
