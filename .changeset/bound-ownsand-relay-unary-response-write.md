---
"ownsand-api": patch
---

Bound the response write of a unary relay `WriteFile` call at its call deadline plus a 5-second allowance, so that a blocked response write cannot outlive the documented call deadline.
