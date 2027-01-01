---
"ownsand-agent": patch
---

Report the Windows recovery service as running only after the launcher starts the job-bound agent process. If payload creation or launch fails, the service stays in start-pending until it ends with the service-specific failure.
