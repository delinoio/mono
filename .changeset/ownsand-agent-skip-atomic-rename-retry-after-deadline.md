---
"ownsand-agent": patch
---

Stop the Windows atomic rename retry from starting a new attempt after its retry budget is used up when the context check before the attempt returns late.
