---
"ownsand-agent": patch
---

Stop the agent startup with a state error when `execs.json` holds a top-level JSON `null`, instead of replacing the exec records with an empty list.
