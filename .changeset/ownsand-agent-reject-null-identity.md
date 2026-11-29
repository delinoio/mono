---
"ownsand-agent": patch
---

Report an identity file containing JSON `null` as a read error. The agent exits with code 1 when it reads this file during startup, status, or enrollment.
