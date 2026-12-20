---
"ownsand-agent": patch
---

Give an abandoned process-runtime supervisor time to finish its cleanup before the runtime kills it. The cleanup runs under one five-second budget and the reaper waits that budget plus a margin, so a slow stop confirmation can no longer leave the helper's process group running.
