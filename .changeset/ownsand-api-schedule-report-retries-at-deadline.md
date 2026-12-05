---
"ownsand-api": patch
---

Wake the usage reporter at the stored retry deadline of an outbox row, also when the deadline is less than one second away, instead of rounding the wait up to one second.
