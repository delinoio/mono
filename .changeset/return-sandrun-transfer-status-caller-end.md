---
"sandrun-cli": patch
---

Return `canceled` or `deadline_exceeded` from `transfer_status` for a known transfer when the caller cancels or its deadline ends, instead of a progress snapshot. The transfer stays pollable.
