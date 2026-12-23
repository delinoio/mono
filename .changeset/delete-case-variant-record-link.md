---
"ownsand-agent": patch
---

Final device removal now deletes a case-variant hard link to the state record (such as `Agent.json` on a case-sensitive file system) instead of leaving it in the state directory.
