---
"@apps/console": patch
---

Reject a fractional vCPU, memory, or disk draft in the SandRun runner profile dialog as a field error without sending an update, and read profile resource fields with the selected console language so `1,5` is never saved as `15`.
