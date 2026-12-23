---
"ownsand-agent": patch
---

Report an unreadable saved `agent.json` before `enroll` sends the enrollment call, so the one-time token is not spent on a local failure.
