---
"ownsand-agent": patch
---

Save the published CREATING record again when a create crosses its maximum deadline during the RUNNING save and the first DELETING commit fails, so the saved record, the state report and the create reply agree and a restart before the retry keeps the MAX_TTL_EXPIRED end.
