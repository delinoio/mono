---
"ownsand-sdk": patch
---

A relay stream that the 90-second idle limit cancelled no longer delivers a late frame or reports a clean end as a normal rotation. The attempt ends with `StreamIdleError`, and recovery continues from the delivered offsets.
