---
"ownsand-agent": patch
---

Report an unreadable or malformed `agent.json` in `ownsand-agent status` and exit with code 1, after the readable sections print. An absent file is still not an error.
