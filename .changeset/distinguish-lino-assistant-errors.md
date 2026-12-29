---
"@servers/lino-api": patch
---

Return `resource_exhausted` when the assistant queue is full and `failed_precondition` when the current task state disallows an action.
