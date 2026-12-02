---
"sandrun-api": patch
---

Delay a GitHub surplus check through the connection pool when its claim session closes, so a timed-out check no longer stays first in line and starves healthy due checks.
