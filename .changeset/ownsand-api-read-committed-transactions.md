---
"ownsand-api": patch
---

Use Read Committed for ordinary OwnSand API transactions so concurrent storage samples for the same window succeed without counting usage twice.
