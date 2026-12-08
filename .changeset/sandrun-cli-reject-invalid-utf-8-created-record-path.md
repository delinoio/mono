---
"sandrun-cli": patch
---

Reject a sync created-file record whose path is not valid UTF-8 with `failed_precondition`, as for other invalid records.
