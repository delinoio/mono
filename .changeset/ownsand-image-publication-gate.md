---
"ownsand-agent": patch
---

Let active base-image reads finish before publishing a rebuilt image. New reads wait while publication is pending, so overlapping sandbox creates cannot keep the rebuild waiting.
